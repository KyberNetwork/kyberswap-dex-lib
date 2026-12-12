package tokentax

import (
	"context"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/KyberNetwork/blockchain-toolkit/time/durationjson"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax/tokentaxtest"
)

type probedTax = tokentaxtest.Tax

var probed = tokentaxtest.Probed

func TestResolve(t *testing.T) {
	t.Parallel()
	tokens := []common.Address{common.HexToAddress("0xA0"), common.HexToAddress("0xB0")}
	untaxed := &TaxInfo{}
	taxedAt := func(token string, buy, sell uint64) *TaxInfo {
		return &TaxInfo{Token: token, BuyTaxBps: uint256.NewInt(buy), SellTaxBps: uint256.NewInt(sell)}
	}
	const a, b = "0x00000000000000000000000000000000000000a0", "0x00000000000000000000000000000000000000b0"
	for name, tc := range map[string]struct {
		taxes  []probedTax
		want   *TaxInfo
		miss   missReason
		stored *TaxInfo
	}{
		"both measured untaxed":               {[]probedTax{probed(0, 0, 0), probed(0, 0, 0)}, untaxed, 0, nil},
		"the taxed token":                     {[]probedTax{probed(0, 0, 0), probed(0, 100, 300)}, taxedAt(b, 100, 300), 0, nil},
		"sell reverted is a 100% sell tax":    {[]probedTax{probed(0, 0, 0), probed(1, 0, 10000)}, taxedAt(b, 0, 10000), 0, nil},
		"a taxed token beats one out of gas":  {[]probedTax{probed(statusOutOfGas, 0, 0), probed(0, 100, 100)}, taxedAt(b, 100, 100), 0, nil},
		"of two taxed tokens the more severe": {[]probedTax{probed(0, 500, 500), probed(1, 0, 10000)}, taxedAt(b, 0, 10000), 0, nil},
		"of two taxed tokens the higher rate": {[]probedTax{probed(0, 700, 0), probed(0, 300, 300)}, taxedAt(a, 700, 0), 0, nil},
		"out of gas: backed off":              {[]probedTax{probed(0, 0, 0), probed(statusOutOfGas, 0, 0)}, nil, missTransient, nil},
		"the venue holds too little: soon": {[]probedTax{probed(statusOutOfGas, 0, 0), probed(statusVenueShort, 0, 0)},
			nil, missSoon, nil},
		"a 100% buy, nothing to sell: the sell untaxed": {[]probedTax{probed(0, 0, 0), probed(0, 10000, 10000)},
			taxedAt(b, 10000, 0), 0, nil},
		"a sell measured on a short sample replaces a stored ban": {
			[]probedTax{probed(0, 0, 0), probed(0, 9990, 50)}, taxedAt(b, 9990, 50), 0, taxedAt(b, 9990, 10000)},

		// The venue cannot send a token (FAILED): no answer for it, whatever the other token did.
		"a token the venue cannot send beside an untaxed one: no answer": {
			[]probedTax{probed(2, 0, 0), probed(0, 0, 0)}, nil, missTransient, nil},
		"a token the venue cannot send beside a taxed one: the taxed one": {
			[]probedTax{probed(2, 0, 0), probed(0, 100, 100)}, taxedAt(b, 100, 100), 0, nil},
		"a token the venue cannot send beside a sell reverted: the sell ban": {
			[]probedTax{probed(statusSellReverted, 0, 10000), probed(2, 0, 0)}, taxedAt(a, 0, 10000), 0, nil},
		"a token the venue cannot send, its tax stored: no answer, the stored tax stands": {
			[]probedTax{probed(2, 0, 0), probed(0, 0, 0)}, nil, missTransient, taxedAt(a, 300, 300)},
		"a token the venue cannot send, its heavier tax stored beside a taxed one: no answer": {
			[]probedTax{probed(2, 0, 0), probed(0, 100, 100)}, nil, missTransient, taxedAt(a, 500, 500)},
		"every token the venue cannot send: no answer": {[]probedTax{probed(2, 0, 0), probed(2, 0, 0)},
			nil, missTransient, nil},
		"a token the venue cannot send beside one short: soon": {[]probedTax{probed(2, 0, 0), probed(statusVenueShort, 0, 0)},
			nil, missSoon, nil},

		// A sell that hit the pair's lock (SELL_LOCKED) is not run: untaxed, never guessed nor kept.
		"sell locked: the buy, the sell untaxed": {[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 400, 400)},
			taxedAt(b, 400, 0), 0, nil},
		"sell locked with no buy tax, nothing stored: untaxed": {[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 0, 0)},
			untaxed, 0, nil},
		"sell locked, its sell stored at the same buy: the sell untaxed": {
			[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 400, 400)}, taxedAt(b, 400, 0), 0, taxedAt(b, 400, 900)},
		"sell locked, no buy tax, its sell-only tax stored: untaxed": {
			[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 0, 0)}, untaxed, 0, taxedAt(b, 0, 400)},
		"sell locked, no buy tax, its tax stored: untaxed": {
			[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 0, 0)}, untaxed, 0, taxedAt(b, 400, 400)},
		"measured out of the lock: as measured": {[]probedTax{probed(0, 0, 0), probed(0, 400, 900)}, taxedAt(b, 400, 900), 0,
			taxedAt(b, 400, 400)},

		// A stored tax of a token not answered this run.
		"a heavier stored tax of a token unmeasured now: no answer": {
			[]probedTax{probed(0, 100, 100), probed(statusOutOfGas, 0, 0)}, nil, missTransient, taxedAt(b, 900, 900)},
		"a heavier stored tax of a token short now: soon": {
			[]probedTax{probed(0, 100, 100), probed(statusVenueShort, 0, 0)}, nil, missSoon, taxedAt(b, 900, 900)},
		"a lighter stored tax of a token unmeasured now: the measured one": {
			[]probedTax{probed(0, 500, 500), probed(statusOutOfGas, 0, 0)}, taxedAt(a, 500, 500), 0, taxedAt(b, 100, 100)},
		"a stored tax of its token measured untaxed now: untaxed": {
			[]probedTax{probed(0, 0, 0), probed(0, 0, 0)}, untaxed, 0, taxedAt(b, 900, 900)},
		"a stored tax of a token not in the pool: the answer": {
			[]probedTax{probed(0, 100, 100), probed(statusOutOfGas, 0, 0)}, taxedAt(a, 100, 100), 0,
			taxedAt("0x00000000000000000000000000000000000000c0", 900, 900)},
	} {
		got, miss, ok := resolve(tokens, probeResult{Taxes: tc.taxes}, tc.stored, false)
		assert.Equal(t, tc.want, got, name)
		assert.Equal(t, tc.want != nil, ok, name)
		assert.Equal(t, tc.miss, miss, name)
	}

	// A token a PoolManager cannot send beside one it measured: no answer there either (a take runs
	// no swap), as for a lone token (a V4 pool of the native currency and one token).
	for _, taxes := range [][]probedTax{{probed(2, 0, 0)}, {probed(2, 0, 0), probed(0, 0, 0)}} {
		got, miss, ok := resolve(tokens[:len(taxes)], probeResult{Taxes: taxes}, nil, true)
		assert.Nil(t, got)
		assert.False(t, ok)
		assert.Equal(t, missTransient, miss)
	}

	// A V4 swap runs inside its PoolManager's unlock, as the probe does: a sell hitting that lock
	// reverts in the swap as well, so it is a ban, whatever is stored.
	for name, tc := range map[string]struct {
		taxes  []probedTax
		stored *TaxInfo
		want   *TaxInfo
	}{
		"with a buy tax":                   {[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 400, 400)}, nil, taxedAt(b, 400, 10000)},
		"no buy tax, a lower sell stored":  {[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 0, 0)}, taxedAt(b, 400, 900), taxedAt(b, 0, 10000)},
		"the other token measured untaxed": {[]probedTax{probed(statusSellLocked, 0, 0), probed(0, 0, 0)}, nil, taxedAt(a, 0, 10000)},
	} {
		got, miss, ok := resolve(tokens, probeResult{Taxes: tc.taxes}, tc.stored, true)
		assert.Equal(t, tc.want, got, name)
		assert.True(t, ok, name)
		assert.Zero(t, miss, name)
	}
}

func newProbeNode(t *testing.T, answer func() ([]byte, error)) (*tokentaxtest.Node, *ethclient.Client) {
	t.Helper()
	n := tokentaxtest.NewNode(t, tokenTaxProbe, 1, 100, answer, nil)
	return n, n.Client().GetETHClient()
}

func probeAnswer(t *testing.T, taxes ...probedTax) func() ([]byte, error) {
	return tokentaxtest.Answer(t, tokenTaxProbe, taxes...)
}

func scheduledTax(info TaxInfo, at, interval int64) *TaxInfo {
	return scheduled(&info, at, interval)
}

func TestTrack(t *testing.T) {
	t.Parallel()
	const now, hour, day = 1_000_000, MinCheckInterval, MaxCheckInterval
	var (
		venue   = common.HexToAddress("0x1234")
		tokens  = []common.Address{common.HexToAddress("0xA0"), common.HexToAddress("0xB0")}
		on      = Config{Enabled: lo.ToPtr(true)}
		block   = big.NewInt(100)
		untaxed = TaxInfo{}
		failed  = func() ([]byte, error) { return nil, errors.New("rate limited") }
	)
	measured := func(info *TaxInfo) *TaxInfo { // answered at block
		info.Block = block.Uint64()
		return info
	}
	taxed := func(bps uint64) TaxInfo {
		return TaxInfo{Token: "0x00000000000000000000000000000000000000b0", BuyTaxBps: uint256.NewInt(bps),
			SellTaxBps: uint256.NewInt(bps)}
	}

	t.Run("probes the tokens against the venue, of its kind, at the block", func(t *testing.T) {
		node, caller := newProbeNode(t, probeAnswer(t, probed(0, 0, 0), probed(0, 100, 100)))
		got := Track(t.Context(), caller, Request{Pool: "0xpool", Kind: VenueV4PoolManager, Venue: venue, Tokens: tokens,
			Block: block, Now: now, Config: on})
		assert.Equal(t, measured(scheduledTax(taxed(100), now+hour, hour)), got)
		require.Len(t, node.Args, 5)
		assert.Equal(t, uint8(VenueV4PoolManager), node.Args[0])
		assert.Equal(t, venue, node.Args[1])
		assert.Equal(t, tokens, node.Args[2])
		assert.Equal(t, big.NewInt(probeAmount), node.Args[3])
		assert.Equal(t, "0x64", node.Tag, "pinned to the refresh's block")
		assert.Equal(t, common.Address{}, node.Args[4], "a PoolManager takes no quote source")
	})

	t.Run("a V2 pair takes the configured quote source; a PoolManager never does", func(t *testing.T) {
		source := common.HexToAddress("0x000000000004444c5dc75cB358380D2e3dE08A90")
		cfg := Config{Enabled: lo.ToPtr(true), QuoteSource: source.Hex()}
		for kind, want := range map[VenueKind]common.Address{VenueV2Pair: source, VenueV4PoolManager: {}} {
			node, caller := newProbeNode(t, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)))
			Track(t.Context(), caller, Request{Pool: "0xpool", Kind: kind, Venue: venue, Tokens: tokens, Now: now, Config: cfg})
			require.Len(t, node.Args, 5)
			assert.Equal(t, want, node.Args[4], "kind %d", kind)
		}
	})

	t.Run("a read behind the block measured at keeps the stored tax, due or not, unprobed", func(t *testing.T) {
		stored := scheduledTax(taxed(100), now, hour) // due
		stored.Block = block.Uint64() + 1
		_, caller := newProbeNode(t, func() ([]byte, error) { t.Fatal("probed"); return nil, nil })
		for range 2 { // as often as a lagging node answers
			assert.Same(t, stored, Track(t.Context(), caller, Request{Pool: "0xpool", Stored: stored, Venue: venue,
				Tokens: tokens, Block: block, Now: now, Config: on}))
		}
	})

	t.Run("a read behind a block the pool was seen at keeps the tax and raises its block to it", func(t *testing.T) {
		_, caller := newProbeNode(t, func() ([]byte, error) { t.Fatal("probed"); return nil, nil })
		stored := scheduledTax(taxed(100), now, hour) // due, measured at 90
		stored.Block = 90
		got := Track(t.Context(), caller, Request{Pool: "0xpool", Stored: stored, Venue: venue, Tokens: tokens,
			Block: block, Seen: 110, Now: now, Config: on})
		want := *stored
		want.Block = 110
		assert.Equal(t, &want, got)
		assert.EqualValues(t, 90, stored.Block, "stored not modified")
		// the caller's own mark went back with that read: the raised block still holds
		assert.Same(t, got, Track(t.Context(), caller, Request{Pool: "0xpool", Stored: got, Venue: venue,
			Tokens: tokens, Block: block, Seen: 100, Now: now, Config: on}))
		// a new pool: nothing known, the mark alone, probed when due at a newer block
		mark := Track(t.Context(), caller, Request{Pool: "0xpool", Venue: venue,
			Tokens: tokens, Block: block, Seen: 110, Now: now, Config: on})
		assert.Equal(t, &TaxInfo{Block: 110}, mark)
		raw, err := json.Marshal(mark)
		require.NoError(t, err)
		var persisted TaxInfo
		require.NoError(t, json.Unmarshal(raw, &persisted))
		later, laterCaller := newProbeNode(t, probeAnswer(t, probed(0, 0, 0), probed(0, 100, 100)))
		got = Track(t.Context(), laterCaller, Request{Pool: "0xpool", Stored: &persisted, Venue: venue, Tokens: tokens,
			Block: big.NewInt(120), Now: now, Config: on})
		assert.EqualValues(t, 1, later.Calls.Load(), "probed at once, not spread as a detector's record")
		probedNow := scheduledTax(taxed(100), now+hour, hour)
		probedNow.Block = 120
		assert.Equal(t, probedNow, got)
	})

	t.Run("the block measured at: the read's when answered, else the stored one", func(t *testing.T) {
		for name, tc := range map[string]struct {
			read   *big.Int
			answer func() ([]byte, error)
			want   uint64
		}{
			"answered at the same block": {block, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)), 100},
			"answered at a later block":  {big.NewInt(101), probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)), 101},
			"no answer keeps the stored": {big.NewInt(101), failed, 100},
		} {
			stored := scheduledTax(untaxed, now, hour)
			stored.Block = 100
			node, caller := newProbeNode(t, tc.answer)
			got := Track(t.Context(), caller, Request{Pool: "0xpool", Stored: stored, Venue: venue, Tokens: tokens,
				Block: tc.read, Now: now, Config: on})
			assert.Equal(t, int32(1), node.Calls.Load(), name)
			assert.Equal(t, tc.want, got.Block, name)
		}
	})

	t.Run("a read at an unknown block: unprobed once a block is known, else at the latest", func(t *testing.T) {
		stored := scheduledTax(untaxed, now, hour) // due
		stored.Block = 100
		_, caller := newProbeNode(t, func() ([]byte, error) { t.Fatal("probed"); return nil, nil })
		for _, read := range []*big.Int{nil, big.NewInt(0), big.NewInt(-5)} {
			assert.Same(t, stored, Track(t.Context(), caller, Request{Pool: "0xpool", Stored: stored, Venue: venue,
				Tokens: tokens, Block: read, Now: now, Config: on}), "%v", read)
			assert.Equal(t, &TaxInfo{Block: 90}, Track(t.Context(), caller, Request{Pool: "0xpool", Venue: venue,
				Tokens: tokens, Block: read, Seen: 90, Now: now, Config: on}), "seen, %v", read)
		}
		for _, read := range []*big.Int{big.NewInt(0), big.NewInt(-5)} {
			node, caller := newProbeNode(t, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)))
			got := Track(t.Context(), caller, Request{Pool: "0xpool", Venue: venue, Tokens: tokens,
				Block: read, Now: now, Config: on})
			assert.Equal(t, "latest", node.Tag, "block %v: not pinned", read)
			assert.Zero(t, got.Block)
		}
	})

	t.Run("a sell locked: a ban in a PoolManager, where the swap reverts too; in a pair, untaxed", func(t *testing.T) {
		b := "0x00000000000000000000000000000000000000b0"
		for name, tc := range map[string]struct {
			kind        VenueKind
			quoteSource string
			sell        uint64
		}{
			"PoolManager":              {VenueV4PoolManager, "", 10000},
			"pair":                     {VenueV2Pair, "", 0},
			"pair with a quote source": {VenueV2Pair, "0x000000000004444c5dc75cB358380D2e3dE08A90", 0},
		} {
			_, caller := newProbeNode(t, probeAnswer(t, probed(0, 0, 0), probed(statusSellLocked, 400, 400)))
			cfg := on
			cfg.QuoteSource = tc.quoteSource
			got := Track(t.Context(), caller, Request{Pool: "0xpool", Kind: tc.kind, Venue: venue, Tokens: tokens,
				Now: now, Config: cfg})
			assert.Equal(t, scheduledTax(TaxInfo{Token: b, BuyTaxBps: uint256.NewInt(400),
				SellTaxBps: uint256.NewInt(tc.sell)}, now+hour, hour), got, name)
		}
	})

	t.Run("no ERC-20 token: untaxed, unprobed", func(t *testing.T) {
		_, caller := newProbeNode(t, func() ([]byte, error) { t.Fatal("probed"); return nil, nil })
		got := Track(t.Context(), caller, Request{Pool: "0xpool", Venue: venue, Now: now, Config: on})
		assert.Equal(t, scheduledTax(untaxed, now+hour, hour), got)
	})

	t.Run("the probe is sent from the configured origin, else the zero address", func(t *testing.T) {
		origin := common.HexToAddress("0x00000000000000000000000000000000000000f1")
		for _, bad := range []string{"0x12", "0x12zz"} { // no address: never padded into one
			caller := &recordingCaller{}
			Track(t.Context(), caller, Request{Pool: "0xpool", Venue: venue, Tokens: tokens, Now: now,
				Config: Config{Enabled: lo.ToPtr(true), ProbeOrigin: bad}})
			require.NotEmpty(t, caller.from)
			assert.Equal(t, common.Address{}, caller.from[len(caller.from)-1], bad)
		}
		for want, cfg := range map[common.Address]Config{
			origin:           {Enabled: lo.ToPtr(true), ProbeOrigin: origin.Hex()},
			common.Address{}: on,
		} {
			caller := &recordingCaller{}
			Track(t.Context(), caller, Request{Pool: "0xpool", Venue: venue, Tokens: tokens, Now: now, Config: cfg})
			require.NotEmpty(t, caller.from, "probed")
			assert.Equal(t, want, caller.from[len(caller.from)-1])
		}

		// the node's gas cap is probed once per caller and origin, not on every probe
		caller := &recordingCaller{}
		cfg := Config{Enabled: lo.ToPtr(true), ProbeOrigin: origin.Hex()}
		Track(t.Context(), caller, Request{Pool: "0xpool", Venue: venue, Tokens: tokens, Now: now, Config: cfg})
		first := len(caller.from)
		Track(t.Context(), caller, Request{Pool: "0xpool", Venue: venue, Tokens: tokens, Now: now, Config: cfg})
		assert.Equal(t, first+1, len(caller.from), "the second probe alone")
	})

	t.Run("the probe is sent the configured gas, else 5M", func(t *testing.T) {
		for want, cfg := range map[uint64]Config{
			50_000_000: {Enabled: lo.ToPtr(true), ProbeGas: 50_000_000},
			5_000_000:  on,
		} {
			caller := &recordingCaller{}
			Track(t.Context(), caller, Request{Pool: "0xpool", Venue: venue, Tokens: tokens, Now: now, Config: cfg})
			require.NotEmpty(t, caller.gas, "probed")
			assert.Equal(t, want, caller.gas[len(caller.gas)-1])
		}
	})

	t.Run("no caller: the stored tax, unprobed", func(t *testing.T) {
		stored := scheduledTax(taxed(100), now, hour)
		for _, caller := range []ephemeral.Caller{nil, (*ethclient.Client)(nil)} { // the second: an ethrpc.Client{}'s
			assert.Same(t, stored, Track(t.Context(), caller, Request{Pool: "0xpool", Stored: stored, Venue: venue,
				Tokens: tokens, Now: now, Config: on}))
		}
	})

	t.Run("a detector's untaxed answer gets its first probe within a day, unprobed now", func(t *testing.T) {
		_, caller := newProbeNode(t, func() ([]byte, error) { t.Fatal("probed"); return nil, nil })
		got := Track(t.Context(), caller, Request{Pool: "0xpool", Stored: &TaxInfo{},
			Venue: venue, Tokens: tokens, Now: now, Config: on})
		assert.GreaterOrEqual(t, got.NextCheckAt, int64(now))
		assert.Less(t, got.NextCheckAt, now+day)
	})

	for name, tc := range map[string]struct {
		cfg       Config
		stored    *TaxInfo
		overrides bool
		answer    func() ([]byte, error)
		want      *TaxInfo
	}{
		"overrides keep the stored tax":         {cfg: on, stored: scheduledTax(taxed(100), now, hour), overrides: true, want: scheduledTax(taxed(100), now, hour)},
		"not due: untaxed kept unprobed":        {cfg: on, stored: scheduledTax(untaxed, now+1, hour), want: scheduledTax(untaxed, now+1, hour)},
		"not due: taxed kept unprobed":          {cfg: on, stored: scheduledTax(taxed(100), now+1, hour), want: scheduledTax(taxed(100), now+1, hour)},
		"a detector's tax is probed now":        {cfg: on, stored: &TaxInfo{Token: "0xb0", SellTaxBps: uint256.NewInt(100)}, answer: probeAnswer(t, probed(0, 0, 0), probed(0, 100, 100)), want: measured(scheduledTax(taxed(100), now+hour, hour))},
		"due, the same taxed answer: doubles":   {cfg: on, stored: scheduledTax(taxed(100), now, hour), answer: probeAnswer(t, probed(0, 0, 0), probed(0, 100, 100)), want: measured(scheduledTax(taxed(100), now+2*hour, 2*hour))},
		"due, the same untaxed answer: doubles": {cfg: on, stored: scheduledTax(untaxed, now, 2*hour), answer: probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)), want: measured(scheduledTax(untaxed, now+4*hour, 4*hour))},
		"due, untaxed at the cap stays":         {cfg: on, stored: scheduledTax(untaxed, now, day), answer: probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)), want: measured(scheduledTax(untaxed, now+day, day))},
		"due, the tax changed: an hour":         {cfg: on, stored: scheduledTax(untaxed, now, day), answer: probeAnswer(t, probed(0, 0, 0), probed(0, 500, 500)), want: measured(scheduledTax(taxed(500), now+hour, hour))},
		"a failed call keeps a tax, backs off":  {cfg: on, stored: scheduledTax(taxed(100), now, 2*hour), answer: failed, want: scheduledTax(taxed(100), now+4*hour, 4*hour)},
		"a failed call backs off when untaxed":  {cfg: on, stored: scheduledTax(untaxed, now, 2*hour), answer: failed, want: scheduledTax(untaxed, now+4*hour, 4*hour)},
		"a failed call on a new pool":           {cfg: on, answer: failed, want: scheduledTax(TaxInfo{}, now+hour, hour)},
		"a reverting transfer, the other sent: no answer, an hour": {cfg: on, answer: probeAnswer(t, probed(0, 0, 0), probed(2, 0, 0)),
			want: scheduledTax(TaxInfo{}, now+hour, hour)},
		"every transfer reverts: an hour":      {cfg: on, answer: probeAnswer(t, probed(2, 0, 0), probed(2, 0, 0)), want: scheduledTax(TaxInfo{}, now+hour, hour)},
		"the venue holds too little: a minute": {cfg: on, answer: probeAnswer(t, probed(0, 0, 0), probed(statusVenueShort, 0, 0)), want: scheduledTax(TaxInfo{}, now+SoonCheckInterval, SoonCheckInterval)},
		"the configured intervals": {cfg: Config{Enabled: lo.ToPtr(true), MinInterval: durationjson.Duration{Duration: 10 * time.Minute},
			MaxInterval: durationjson.Duration{Duration: 30 * time.Minute}}, stored: scheduledTax(untaxed, now, 20*60),
			answer: probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)), want: measured(scheduledTax(untaxed, now+30*60, 30*60))},
	} {
		t.Run(name, func(t *testing.T) {
			answer := tc.answer
			if answer == nil {
				answer = func() ([]byte, error) { t.Fatal("probed"); return nil, nil }
			}
			node, caller := newProbeNode(t, answer)
			got := Track(t.Context(), caller, Request{Pool: "0xpool", Stored: tc.stored, Kind: VenueV2Pair, Venue: venue,
				Tokens: tokens, Block: block, Now: now, Overrides: tc.overrides, Config: tc.cfg})
			assert.Equal(t, tc.want, got)
			wantCalls := int32(0)
			if tc.answer != nil {
				wantCalls = 1
			}
			assert.Equal(t, wantCalls, node.Calls.Load())
		})
	}
}

// recordingCaller records the sender and gas of every call, and answers none.
type recordingCaller struct {
	from []common.Address
	gas  []uint64
}

func (c *recordingCaller) CallContract(_ context.Context, msg ethereum.CallMsg, _ *big.Int) ([]byte, error) {
	c.from, c.gas = append(c.from, msg.From), append(c.gas, msg.Gas)
	return nil, errors.New("no node")
}
