package tokentax

import (
	"errors"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KyberNetwork/blockchain-toolkit/time/durationjson"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/holiman/uint256"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

type probedTax = struct {
	Status  uint8
	BuyBps  *big.Int
	SellBps *big.Int
}

func probed(status uint8, buy, sell int64) probedTax {
	return probedTax{Status: status, BuyBps: big.NewInt(buy), SellBps: big.NewInt(sell)}
}

func TestResolve(t *testing.T) {
	t.Parallel()
	tokens := []common.Address{common.HexToAddress("0xA0"), common.HexToAddress("0xB0")}
	untaxed := &TaxInfo{Checked: true}
	taxedAt := func(token string, buy, sell uint64) *TaxInfo {
		return &TaxInfo{Token: token, BuyTaxBps: uint256.NewInt(buy), SellTaxBps: uint256.NewInt(sell), Checked: true}
	}
	const a, b = "0x00000000000000000000000000000000000000a0", "0x00000000000000000000000000000000000000b0"
	for name, tc := range map[string]struct {
		taxes  []probedTax
		want   *TaxInfo
		miss   Miss
		stored *TaxInfo
	}{
		"both measured untaxed":               {[]probedTax{probed(0, 0, 0), probed(0, 0, 0)}, untaxed, 0, nil},
		"the taxed token":                     {[]probedTax{probed(0, 0, 0), probed(0, 100, 300)}, taxedAt(b, 100, 300), 0, nil},
		"sell reverted is a 100% sell tax":    {[]probedTax{probed(0, 0, 0), probed(1, 0, 10000)}, taxedAt(b, 0, 10000), 0, nil},
		"a taxed token beats an unmeasured":   {[]probedTax{probed(2, 0, 0), probed(0, 100, 100)}, taxedAt(b, 100, 100), 0, nil},
		"of two taxed tokens the more severe": {[]probedTax{probed(0, 500, 500), probed(1, 0, 10000)}, taxedAt(b, 0, 10000), 0, nil},
		"of two taxed tokens the higher rate": {[]probedTax{probed(0, 700, 0), probed(0, 300, 300)}, taxedAt(a, 700, 0), 0, nil},
		"a reverting transfer: backed off":    {[]probedTax{probed(2, 0, 0), probed(0, 0, 0)}, nil, MissTransient, nil},
		"out of gas: backed off":              {[]probedTax{probed(0, 0, 0), probed(statusOutOfGas, 0, 0)}, nil, MissTransient, nil},
		"sell locked: sell taken as buy":      {[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 400, 400)}, taxedAt(b, 400, 400), 0, nil},
		"sell locked with no buy tax: no answer": {[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 0, 0)},
			nil, MissTransient, nil},
		"sell locked, no buy tax, its tax stored: buy 0, the stored sell": {
			[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 0, 0)}, taxedAt(b, 0, 400), 0, taxedAt(b, 400, 400)},
		"sell locked, no buy tax, another token's tax stored: no answer": {
			[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 0, 0)}, nil, MissTransient, taxedAt(a, 400, 400)},
		"the venue holds too little: soon": {[]probedTax{probed(statusOutOfGas, 0, 0), probed(statusVenueShort, 0, 0)},
			nil, MissSoon, nil},
		"sell locked, its higher sell stored: the buy, the stored sell": {
			[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 300, 300)}, taxedAt(b, 300, 900), 0, taxedAt(b, 300, 900)},
		"sell locked, its buy changed: sell taken as buy, the stored sell dropped": {
			[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 300, 300)}, taxedAt(b, 300, 300), 0, taxedAt(b, 2500, 2500)},
		"sell locked, a ban stored at the same buy: the ban stands": {
			[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 100, 100)}, taxedAt(b, 100, 10000), 0, taxedAt(b, 100, 10000)},
		"sell locked, a sell-only tax adds a buy tax: a new setting, sell taken as buy": {
			[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 300, 300)}, taxedAt(b, 300, 300), 0, taxedAt(b, 0, 900)},
		"sell locked, its buy changed from a ban: sell taken as buy": {
			[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 300, 300)}, taxedAt(b, 300, 300), 0, taxedAt(b, 100, 10000)},
		"sell locked, its lower sell stored: sell taken as buy": {
			[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 300, 300)}, taxedAt(b, 300, 300), 0, taxedAt(b, 100, 100)},
		"sell locked, no buy tax, its buy alone stored: no answer": {
			[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 0, 0)}, nil, MissTransient, taxedAt(b, 400, 0)},
		"sell locked, no buy tax, its stored sell nil: no answer": {
			[]probedTax{probed(0, 0, 0), probed(statusSellLocked, 0, 0)}, nil, MissTransient,
			&TaxInfo{Token: b, BuyTaxBps: uint256.NewInt(400), Checked: true}},
		"a sell measured on a short sample replaces a stored ban": {
			[]probedTax{probed(0, 0, 0), probed(0, 9990, 50)}, taxedAt(b, 9990, 50), 0, taxedAt(b, 9990, 10000)},
		"a heavier stored tax of a token unmeasured now: no answer": {
			[]probedTax{probed(0, 100, 100), probed(statusOutOfGas, 0, 0)}, nil, MissTransient, taxedAt(b, 900, 900)},
		"a heavier stored tax of a token short now: soon": {
			[]probedTax{probed(0, 100, 100), probed(statusVenueShort, 0, 0)}, nil, MissSoon, taxedAt(b, 900, 900)},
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

// probeNode is a node whose deployless calls are TokenTaxProbe runs answered by answer, counting
// them and recording the arguments of the last.
type probeNode struct {
	calls atomic.Int32
	args  []any
	block string // the block tag of the last call
}

func newProbeNode(t *testing.T, answer func() ([]byte, error)) (*probeNode, *ethclient.Client) {
	t.Helper()
	n := &probeNode{}
	stub := testutil.NewNodeStub(t, 1, 100, func(c testutil.NodeCall) ([]byte, error) {
		require.Nil(t, c.To, "only the probe is called")
		args, err := tokenTaxProbe.UnpackArgs(c.Data)
		require.NoError(t, err)
		n.args, n.block = args, c.Tag
		n.calls.Add(1)
		return answer()
	})
	return n, stub.Client().GetETHClient()
}

func probeAnswer(t *testing.T, taxes ...probedTax) func() ([]byte, error) {
	return func() ([]byte, error) {
		payload, err := tokenTaxProbe.PackResult(taxes)
		require.NoError(t, err)
		return nil, testutil.Revert(payload)
	}
}

func scheduledTax(info TaxInfo, at, interval int64) *TaxInfo {
	info.TaxCheckVersion, info.NextCheckAt, info.CheckInterval = CheckVersion, at, interval
	return &info
}

func TestTrack(t *testing.T) {
	t.Parallel()
	const now, hour, day = 1_000_000, MinCheckInterval, MaxCheckInterval
	var (
		venue   = common.HexToAddress("0x1234")
		tokens  = []common.Address{common.HexToAddress("0xA0"), common.HexToAddress("0xB0")}
		on      = Config{Enabled: lo.ToPtr(true)}
		block   = big.NewInt(100)
		untaxed = TaxInfo{Checked: true}
		failed  = func() ([]byte, error) { return nil, errors.New("rate limited") }
	)
	measured := func(info *TaxInfo) *TaxInfo { info.Block = block.Uint64(); return info } // answered at block
	taxed := func(bps uint64) TaxInfo {
		return TaxInfo{Token: "0x00000000000000000000000000000000000000b0", BuyTaxBps: uint256.NewInt(bps),
			SellTaxBps: uint256.NewInt(bps), Checked: true}
	}

	t.Run("probes the tokens against the venue, of its kind, at the block", func(t *testing.T) {
		node, caller := newProbeNode(t, probeAnswer(t, probed(0, 0, 0), probed(0, 100, 100)))
		got := Track(t.Context(), caller, Request{Pool: "0xpool", Kind: VenueV4PoolManager, Venue: venue, Tokens: tokens,
			Block: block, Now: now, Config: on})
		assert.Equal(t, measured(scheduledTax(taxed(100), now+hour, hour)), got)
		require.Len(t, node.args, 5)
		assert.Equal(t, uint8(VenueV4PoolManager), node.args[0])
		assert.Equal(t, venue, node.args[1])
		assert.Equal(t, tokens, node.args[2])
		assert.Equal(t, big.NewInt(probeAmount), node.args[3])
		assert.Equal(t, "0x64", node.block, "pinned to the refresh's block")
		assert.Equal(t, common.Address{}, node.args[4], "a PoolManager takes no quote source")
	})

	t.Run("a V2 pair takes the configured quote source; a PoolManager never does", func(t *testing.T) {
		source := common.HexToAddress("0x000000000004444c5dc75cB358380D2e3dE08A90")
		cfg := Config{Enabled: lo.ToPtr(true), QuoteSource: source.Hex()}
		for kind, want := range map[VenueKind]common.Address{VenueV2Pair: source, VenueV4PoolManager: {}} {
			node, caller := newProbeNode(t, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)))
			Track(t.Context(), caller, Request{Pool: "0xpool", Kind: kind, Venue: venue, Tokens: tokens, Now: now, Config: cfg})
			require.Len(t, node.args, 5)
			assert.Equal(t, want, node.args[4], "kind %d", kind)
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
		assert.Equal(t, &TaxInfo{Block: 110}, Track(t.Context(), caller, Request{Pool: "0xpool", Venue: venue,
			Tokens: tokens, Block: block, Seen: 110, Now: now, Config: on}))
	})

	t.Run("the block measured at: the read's when answered, else the stored one", func(t *testing.T) {
		for name, tc := range map[string]struct {
			read   *big.Int
			answer func() ([]byte, error)
			want   uint64
		}{
			"answered at the same block":   {block, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)), 100},
			"answered at a later block":    {big.NewInt(101), probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)), 101},
			"answered at an unknown block": {nil, probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)), 100},
			"no answer keeps the stored":   {big.NewInt(101), failed, 100},
		} {
			stored := scheduledTax(untaxed, now, hour)
			stored.Block = 100
			node, caller := newProbeNode(t, tc.answer)
			got := Track(t.Context(), caller, Request{Pool: "0xpool", Stored: stored, Venue: venue, Tokens: tokens,
				Block: tc.read, Now: now, Config: on})
			assert.Equal(t, int32(1), node.calls.Load(), name)
			assert.Equal(t, tc.want, got.Block, name)
		}
	})

	t.Run("a sell locked in a PoolManager is a ban; in a pair, the buy rate", func(t *testing.T) {
		b := "0x00000000000000000000000000000000000000b0"
		for kind, sell := range map[VenueKind]uint64{VenueV4PoolManager: 10000, VenueV2Pair: 400} {
			_, caller := newProbeNode(t, probeAnswer(t, probed(0, 0, 0), probed(statusSellLocked, 400, 400)))
			got := Track(t.Context(), caller, Request{Pool: "0xpool", Kind: kind, Venue: venue, Tokens: tokens, Now: now,
				Config: on})
			assert.Equal(t, scheduledTax(TaxInfo{Token: b, BuyTaxBps: uint256.NewInt(400), SellTaxBps: uint256.NewInt(sell),
				Checked: true}, now+hour, hour), got, "kind %d", kind)
		}
	})

	t.Run("no ERC-20 token: untaxed, unprobed", func(t *testing.T) {
		_, caller := newProbeNode(t, func() ([]byte, error) { t.Fatal("probed"); return nil, nil })
		got := Track(t.Context(), caller, Request{Pool: "0xpool", Venue: venue, Now: now, Config: on})
		assert.Equal(t, scheduledTax(untaxed, now+hour, hour), got)
	})

	t.Run("no caller: the stored tax, unprobed", func(t *testing.T) {
		stored := scheduledTax(taxed(100), now, hour)
		assert.Same(t, stored, Track(t.Context(), nil, Request{Pool: "0xpool", Stored: stored, Venue: venue,
			Tokens: tokens, Now: now, Config: on}))
	})

	t.Run("a detector's untaxed answer gets its first probe within a day, unprobed now", func(t *testing.T) {
		_, caller := newProbeNode(t, func() ([]byte, error) { t.Fatal("probed"); return nil, nil })
		got := Track(t.Context(), caller, Request{Pool: "0xpool", Stored: &TaxInfo{Checked: true, TaxCheckVersion: 1},
			Venue: venue, Tokens: tokens, Now: now, Config: on})
		assert.True(t, got.Checked)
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
		"set off: no probe, no tax":             {cfg: Config{Enabled: lo.ToPtr(false)}, stored: scheduledTax(taxed(100), now, hour), want: nil},
		"overrides keep the stored tax":         {cfg: on, stored: scheduledTax(taxed(100), now, hour), overrides: true, want: scheduledTax(taxed(100), now, hour)},
		"not due: untaxed kept unprobed":        {cfg: on, stored: scheduledTax(untaxed, now+1, hour), want: scheduledTax(untaxed, now+1, hour)},
		"not due: taxed kept unprobed":          {cfg: on, stored: scheduledTax(taxed(100), now+1, hour), want: scheduledTax(taxed(100), now+1, hour)},
		"a detector's tax is probed now":        {cfg: on, stored: &TaxInfo{Token: "0xb0", SellTaxBps: uint256.NewInt(100), Checked: true, TaxCheckVersion: 1}, answer: probeAnswer(t, probed(0, 0, 0), probed(0, 100, 100)), want: measured(scheduledTax(taxed(100), now+hour, hour))},
		"due, the same taxed answer: hourly":    {cfg: on, stored: scheduledTax(taxed(100), now, hour), answer: probeAnswer(t, probed(0, 0, 0), probed(0, 100, 100)), want: measured(scheduledTax(taxed(100), now+hour, hour))},
		"due, the same untaxed answer: doubles": {cfg: on, stored: scheduledTax(untaxed, now, 2*hour), answer: probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)), want: measured(scheduledTax(untaxed, now+4*hour, 4*hour))},
		"due, untaxed at the cap stays":         {cfg: on, stored: scheduledTax(untaxed, now, day), answer: probeAnswer(t, probed(0, 0, 0), probed(0, 0, 0)), want: measured(scheduledTax(untaxed, now+day, day))},
		"due, the tax changed: an hour":         {cfg: on, stored: scheduledTax(untaxed, now, day), answer: probeAnswer(t, probed(0, 0, 0), probed(0, 500, 500)), want: measured(scheduledTax(taxed(500), now+hour, hour))},
		"a failed call keeps a tax, hourly":     {cfg: on, stored: scheduledTax(taxed(100), now, 2*hour), answer: failed, want: scheduledTax(taxed(100), now+hour, hour)},
		"a failed call backs off when untaxed":  {cfg: on, stored: scheduledTax(untaxed, now, 2*hour), answer: failed, want: scheduledTax(untaxed, now+4*hour, 4*hour)},
		"a failed call on a new pool":           {cfg: on, answer: failed, want: scheduledTax(TaxInfo{}, now+hour, hour)},
		"a reverting transfer: an hour":         {cfg: on, answer: probeAnswer(t, probed(0, 0, 0), probed(2, 0, 0)), want: scheduledTax(TaxInfo{}, now+hour, hour)},
		"the venue holds too little: a minute":  {cfg: on, answer: probeAnswer(t, probed(0, 0, 0), probed(statusVenueShort, 0, 0)), want: scheduledTax(TaxInfo{}, now+SoonCheckInterval, SoonCheckInterval)},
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
			assert.Equal(t, wantCalls, node.calls.Load())
		})
	}
}
