package tokentax

import (
	"bytes"
	_ "embed"
	"math/big"
	"testing"

	gethabi "github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core"
	"github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/ethereum/go-ethereum/core/vm/runtime"
	"github.com/ethereum/go-ethereum/params"
	"github.com/goccy/go-json"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tokenTaxProbeMockJSON is TokenTaxProbeMock, the venues and tokens the probe runs against.
//
//go:generate go run github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/ephemeral/contracts TokenTaxProbeMock abi/token_tax_probe_mock.json
//go:embed abi/token_tax_probe_mock.json
var tokenTaxProbeMockJSON []byte

// Kinds of TokenTaxProbeMock.
const (
	mockPlain = iota
	mockTax1Percent
	mockSellBurnsGas
	mockSellReverts
	mockSellReturnsFalse
	mockNoReturnData
	mockSellReturnsOneByte
	mockSellReturnsTwo
	mockBuyReverts
	mockLosesOneWei
	mockVenueShort
	mockBuyBurnsGas
	mockBuyTakesAll
	mockBuyBurnsGasDeeper
	mockTax50Bps
	mockTax1Bps
	mockSellBurnsGasDeeper
	mockBuyPaysMore
	mockSellCreditsMore
	mockVenueHoldsAmount
	mockSellHitsLock
	mockSellTradingLocked
	mockSellRevertsLocked
	mockBuy86Sell2Bps
	mockSellHeavy
	mockFakesMeasured
	mockSellSaysLocked
	mockFakesMeasuredSent
	mockSellDrainsVenue
	mockSellHitsPoolManager
	mockFakesMeasuredHuge
	mockBuyRejectsUnpaid
	mockSellKeepsShare
	mockSellLeavesAmount

	mockSteepPair      = 248
	mockEmptyLockPair  = 249
	mockNoReservesPair = 250
	mockSolidlyPoolOZ5 = 251
	mockUnderpaidPair  = 252
	mockSolidlyPool    = 253
	mockV2Pair         = 254
	mockPoolManager    = 255
)

type evm struct {
	t    *testing.T
	abi  gethabi.ABI
	code []byte
	cfg  *runtime.Config
}

func newEVM(t *testing.T) *evm {
	var mock struct {
		ABI      gethabi.ABI   `json:"abi"`
		Bytecode hexutil.Bytes `json:"bytecode"`
	}
	require.NoError(t, json.Unmarshal(tokenTaxProbeMockJSON, &mock))
	statedb, err := state.New(types.EmptyRootHash, state.NewDatabaseForTesting())
	require.NoError(t, err)
	return &evm{t: t, abi: mock.ABI, code: mock.Bytecode, cfg: &runtime.Config{ChainConfig: params.MergedTestChainConfig,
		Origin: common.HexToAddress("0xabc"), BlockNumber: big.NewInt(1), Time: 1, GasLimit: 30_000_000,
		BaseFee: new(big.Int), BlobBaseFee: new(big.Int), Random: &common.Hash{}, State: statedb}}
}

func (e *evm) deploy(kind uint8, venue common.Address) common.Address {
	args, err := e.abi.Pack("", kind, venue)
	require.NoError(e.t, err)
	_, addr, _, err := runtime.Create(append(bytes.Clone(e.code), args...), e.cfg)
	require.NoError(e.t, err)
	return addr
}

func (e *evm) call(to common.Address, method string, args ...any) {
	data, err := e.abi.Pack(method, args...)
	require.NoError(e.t, err)
	_, _, err = runtime.Call(to, data, e.cfg)
	require.NoError(e.t, err)
}

// probe runs the probe as a node runs the tracker's eth_call: the tracker's gas less the intrinsic
// gas of the creation, and decodes its result as Track does.
func (e *evm) probe(kind VenueKind, venue common.Address, tokens ...common.Address) probeResult {
	return e.probeFunded(kind, venue, common.Address{}, tokens...)
}

// probeFunded is probe with a quote source: the PoolManager a V2 pair's other token is taken from.
func (e *evm) probeFunded(kind VenueKind, venue, quoteSource common.Address, tokens ...common.Address) probeResult {
	return e.probeAmount(kind, venue, quoteSource, big.NewInt(probeAmount), tokens...)
}

// probeAmount is probeFunded with the amount the venue sends, as a retry sizes it.
func (e *evm) probeAmount(kind VenueKind, venue, quoteSource common.Address, amount *big.Int,
	tokens ...common.Address) probeResult {
	data, err := tokenTaxProbe.PackCall(uint8(kind), venue, tokens, amount, quoteSource)
	require.NoError(e.t, err)
	rules := e.cfg.ChainConfig.Rules(e.cfg.BlockNumber, true, e.cfg.Time)
	intrinsic, err := core.IntrinsicGas(data, nil, nil, true, rules, 0)
	require.NoError(e.t, err)
	cfg := *e.cfg
	cfg.GasLimit = probeGas - intrinsic.Sum()
	ret, _, _, err := runtime.Create(data, &cfg)
	require.ErrorIs(e.t, err, vm.ErrExecutionReverted, "the probe never deploys")
	var res probeResult
	require.NoError(e.t, tokenTaxProbe.UnpackCall(ret, &res))
	require.Len(e.t, res.Taxes, len(tokens))
	return res
}

type measured struct {
	status    uint8
	buy, sell int64
}

func (r probeResult) at(i int) measured {
	return measured{r.Taxes[i].Status, int64(r.Taxes[i].BuyBps.Uint64()), int64(r.Taxes[i].SellBps.Uint64())}
}

// TestProbeEVM runs the embedded TokenTaxProbe creation code, as Track sends it, in an in-process
// EVM against mock venues of every kind and mock tokens, with the tracker's gas.
func TestProbeEVM(t *testing.T) {
	t.Parallel()
	venues := map[string]struct {
		kind  VenueKind
		mock  uint8
		pairs bool // the venue holds two tokens: token0 and token1
	}{
		"V2 pair":                        {VenueV2Pair, mockV2Pair, true},
		"Solidly-style pool (Aerodrome)": {VenueV2Pair, mockSolidlyPool, true},
		"Solidly-style pool, OZ 5 lock":  {VenueV2Pair, mockSolidlyPoolOZ5, true},
		"V4 PoolManager":                 {VenueV4PoolManager, mockPoolManager, false},
	}
	// want is what a venue answers once it is unlocked for the sell: a PoolManager, or a pair bought
	// from for real. flash is a pair's answer by flash swap: the sell not run (SELL_LOCKED, the sell
	// taken as the buy) once the probe received something.
	cases := map[string]struct {
		kind  uint8
		want  measured
		flash measured
	}{
		"plain":        {mockPlain, measured{statusMeasured, 0, 0}, measured{statusSellLocked, 0, 0}},
		"1% both ways": {mockTax1Percent, measured{statusMeasured, 100, 100}, measured{statusSellLocked, 100, 100}},
		"a fee sale hitting the venue's lock: sell taken as buy":   {mockSellHitsLock, measured{statusSellLocked, 100, 100}, measured{statusSellLocked, 100, 100}},
		"50 bps both ways, exact":                                  {mockTax50Bps, measured{statusMeasured, 50, 50}, measured{statusSellLocked, 50, 50}},
		"1 bps both ways, exact":                                   {mockTax1Bps, measured{statusMeasured, 1, 1}, measured{statusSellLocked, 1, 1}},
		"sell out of gas a call deeper":                            {mockSellBurnsGasDeeper, measured{statusOutOfGas, 0, 0}, measured{statusSellLocked, 0, 0}},
		"paying out more is no tax":                                {mockBuyPaysMore, measured{statusMeasured, 0, 0}, measured{statusSellLocked, 0, 0}},
		"crediting more is no tax":                                 {mockSellCreditsMore, measured{statusMeasured, 0, 0}, measured{statusSellLocked, 0, 0}},
		"no return data (USDT) is a transfer":                      {mockNoReturnData, measured{statusMeasured, 0, 0}, measured{statusSellLocked, 0, 0}},
		"a wei of share rounding is no tax":                        {mockLosesOneWei, measured{statusMeasured, 0, 0}, measured{statusSellLocked, 0, 0}},
		"sell reverts":                                             {mockSellReverts, measured{statusSellReverted, 0, 10000}, measured{statusSellLocked, 0, 0}},
		"sell returns false":                                       {mockSellReturnsFalse, measured{statusSellReverted, 0, 10000}, measured{statusSellLocked, 0, 0}},
		"sell returns 1 byte":                                      {mockSellReturnsOneByte, measured{statusSellReverted, 0, 10000}, measured{statusSellLocked, 0, 0}},
		"sell returns the word 2":                                  {mockSellReturnsTwo, measured{statusSellReverted, 0, 10000}, measured{statusSellLocked, 0, 0}},
		"buying delivers nothing: 100% both":                       {mockBuyTakesAll, measured{statusMeasured, 10000, 10000}, measured{statusMeasured, 10000, 10000}},
		"sell runs out of gas":                                     {mockSellBurnsGas, measured{statusOutOfGas, 0, 0}, measured{statusSellLocked, 0, 0}},
		"buy runs out of gas":                                      {mockBuyBurnsGas, measured{statusOutOfGas, 0, 0}, measured{statusOutOfGas, 0, 0}},
		"buy runs out of gas a call deeper":                        {mockBuyBurnsGasDeeper, measured{statusOutOfGas, 0, 0}, measured{statusOutOfGas, 0, 0}},
		"buy reverts: failed":                                      {mockBuyReverts, measured{2, 0, 0}, measured{2, 0, 0}},
		"a sell ban naming a lock is a ban, not the venue's lock":  {mockSellTradingLocked, measured{statusSellReverted, 0, 10000}, measured{statusSellLocked, 0, 0}},
		"a sell ban by Locked() is a ban, not the venue's lock":    {mockSellRevertsLocked, measured{statusSellReverted, 0, 10000}, measured{statusSellLocked, 0, 0}},
		"86% buy, 2 bps sell: the round sell reads exact":          {mockBuy86Sell2Bps, measured{statusMeasured, 8600, 2}, measured{statusSellLocked, 8600, 8600}},
		"a sell that uses most of its gas and goes through":        {mockSellHeavy, measured{statusMeasured, 0, 0}, measured{statusSellLocked, 0, 0}},
		"a token faking a measurement: failed":                     {mockFakesMeasured, measured{2, 0, 0}, measured{2, 0, 0}},
		"a token faking another's measurement: failed":             {mockFakesMeasuredSent, measured{2, 0, 0}, measured{2, 0, 0}},
		"a token faking a measurement past any rate: failed alone": {mockFakesMeasuredHuge, measured{2, 0, 0}, measured{2, 0, 0}},
		"a sell leaving the venue with less: 100% sell":            {mockSellDrainsVenue, measured{statusMeasured, 0, 10000}, measured{statusSellLocked, 0, 0}},
		"the venue holds too little: short":                        {mockVenueShort, measured{statusVenueShort, 0, 0}, measured{statusVenueShort, 0, 0}},
		"a sell of the whole balance refused: 99% of it sold":      {mockSellKeepsShare, measured{statusMeasured, 1000, 1000}, measured{statusSellLocked, 1000, 1000}},
		"a sell needing 1e14 left, at a probe's amount: reverted":  {mockSellLeavesAmount, measured{statusSellReverted, 1000, 10000}, measured{statusSellLocked, 1000, 1000}},
	}
	t.Run("a pair sends strictly less than it holds; a PoolManager can send all", func(t *testing.T) {
		t.Parallel()
		for _, v := range []struct {
			kind VenueKind
			mock uint8
			want uint8
		}{{VenueV2Pair, mockV2Pair, statusVenueShort}, {VenueV4PoolManager, mockPoolManager, statusMeasured}} {
			e := newEVM(t)
			venue := e.deploy(v.mock, common.Address{})
			tokens := []common.Address{e.deploy(mockVenueHoldsAmount, venue), e.deploy(mockPlain, venue)}
			e.call(venue, "setTokens", tokens[0], tokens[1])
			assert.Equal(t, v.want, e.probe(v.kind, venue, tokens...).at(0).status, v.mock)
		}
	})

	t.Run("a token the pair does not hold: failed, not a 100% tax", func(t *testing.T) {
		t.Parallel()
		e := newEVM(t)
		venue := e.deploy(mockV2Pair, common.Address{})
		pairTokens := []common.Address{e.deploy(mockPlain, venue), e.deploy(mockPlain, venue)}
		e.call(venue, "setTokens", pairTokens[0], pairTokens[1])
		stranger := e.deploy(mockPlain, venue)
		assert.Equal(t, measured{2, 0, 0}, e.probe(VenueV2Pair, venue, stranger).at(0))
	})

	t.Run("a pair bought for real with quote from a PoolManager is unlocked for the sell", func(t *testing.T) {
		t.Parallel()
		for _, venueMock := range []uint8{mockV2Pair, mockSolidlyPool} {
			for name, tc := range map[string]struct {
				kind    uint8
				pmQuote bool
				want    measured
			}{
				"a fee sale on the sell measures out of the lock": {mockSellHitsLock, true, measured{statusMeasured, 100, 100}},
				"50 bps both ways, exact":                         {mockTax50Bps, true, measured{statusMeasured, 50, 50}},
				"plain":                                           {mockPlain, true, measured{statusMeasured, 0, 0}},
				"sell reverts: still a ban":                       {mockSellReverts, true, measured{statusSellReverted, 0, 10000}},
				"no quote in the PoolManager: flash swap, unsold": {mockSellHitsLock, false, measured{statusSellLocked, 100, 100}},
				"a sell ban naming a lock is still a ban":         {mockSellTradingLocked, true, measured{statusSellReverted, 0, 10000}},
			} {
				for _, tokenIs0 := range []bool{true, false} {
					e := newEVM(t)
					pm := e.deploy(mockPoolManager, common.Address{})
					venue := e.deploy(venueMock, common.Address{})
					token := e.deploy(tc.kind, venue)
					quote := e.deploy(mockPlain, venue)
					if tc.pmQuote {
						e.call(quote, "mint", pm, new(big.Int).Exp(big.NewInt(10), big.NewInt(30), nil))
					}
					if tokenIs0 {
						e.call(venue, "setTokens", token, quote)
					} else {
						e.call(venue, "setTokens", quote, token)
					}
					assert.Equal(t, tc.want, e.probeFunded(VenueV2Pair, venue, pm, token).at(0),
						"%d: %s, token0: %v", venueMock, name, tokenIs0)
				}
			}
		}
	})

	t.Run("a sell needing 1e14 left, at a retry's amount: the 1% kept leaves it, measured", func(t *testing.T) {
		t.Parallel()
		amount := new(big.Int).Exp(big.NewInt(10), big.NewInt(20), nil) // received 9e19, sold 8.91e19, 9e17 kept
		for _, v := range []struct {
			kind VenueKind
			mock uint8
		}{{VenueV2Pair, mockV2Pair}, {VenueV2Pair, mockSolidlyPool}, {VenueV4PoolManager, mockPoolManager}} {
			e := newEVM(t)
			pm := e.deploy(mockPoolManager, common.Address{})
			venue := lo.Ternary(v.kind == VenueV4PoolManager, pm, e.deploy(v.mock, common.Address{}))
			token, quote := e.deploy(mockSellLeavesAmount, venue), e.deploy(mockPlain, venue)
			if v.kind == VenueV2Pair {
				e.call(quote, "mint", pm, new(big.Int).Exp(big.NewInt(10), big.NewInt(30), nil))
				e.call(venue, "setTokens", token, quote)
			}
			quoteSource := lo.Ternary(v.kind == VenueV2Pair, pm, common.Address{})
			assert.Equal(t, measured{statusMeasured, 1000, 1000}, e.probeAmount(v.kind, venue, quoteSource, amount, token).at(0), v.mock)
		}
	})

	t.Run("a pair's lock counts only while this run holds it", func(t *testing.T) {
		t.Parallel()
		e := newEVM(t)
		for name, tc := range map[string]struct {
			kind    VenueKind
			mock    uint8
			pmQuote bool
			want    uint8
		}{
			"in a flash swap: not sold to":                    {VenueV2Pair, mockV2Pair, false, statusSellLocked},
			"bought for real: the pair is unlocked, so a ban": {VenueV2Pair, mockV2Pair, true, statusSellReverted},
			"a PoolManager holds no pair's lock: a ban":       {VenueV4PoolManager, mockPoolManager, false, statusSellReverted},
		} {
			pm := e.deploy(mockPoolManager, common.Address{})
			venue := e.deploy(tc.mock, common.Address{})
			token := e.deploy(mockSellSaysLocked, venue)
			quote := e.deploy(mockPlain, venue)
			if tc.pmQuote {
				e.call(quote, "mint", pm, new(big.Int).Exp(big.NewInt(10), big.NewInt(30), nil))
			}
			e.call(venue, "setTokens", token, quote)
			assert.Equal(t, tc.want, e.probeFunded(tc.kind, venue, pm, token).at(0).status, name)
		}
	})

	t.Run("bought for real, a fee sale through the PoolManager this run unlocked: locked", func(t *testing.T) {
		t.Parallel()
		e := newEVM(t)
		pm := e.deploy(mockPoolManager, common.Address{})
		venue := e.deploy(mockV2Pair, common.Address{})
		token := e.deploy(mockSellHitsPoolManager, venue)
		quote := e.deploy(mockPlain, venue)
		e.call(token, "setFeeVenue", pm)
		e.call(quote, "mint", pm, new(big.Int).Exp(big.NewInt(10), big.NewInt(30), nil))
		e.call(venue, "setTokens", token, quote)
		assert.Equal(t, measured{statusSellLocked, 100, 100}, e.probeFunded(VenueV2Pair, venue, pm, token).at(0))
	})

	t.Run("a curve wanting 3 times the constant-product quote is paid in full", func(t *testing.T) {
		t.Parallel()
		e := newEVM(t)
		pm := e.deploy(mockPoolManager, common.Address{})
		venue := e.deploy(mockSteepPair, common.Address{})
		token := e.deploy(mockSellHitsLock, venue)
		quote := e.deploy(mockPlain, venue)
		e.call(quote, "mint", pm, new(big.Int).Exp(big.NewInt(10), big.NewInt(30), nil))
		e.call(venue, "setTokens", token, quote)
		assert.Equal(t, measured{statusMeasured, 100, 100}, e.probeFunded(VenueV2Pair, venue, pm, token).at(0))
	})

	t.Run("a pair in its flash swap is not sold to, whatever its lock reverts with", func(t *testing.T) {
		t.Parallel()
		for kind, want := range map[uint8]measured{
			mockSellReverts:  {statusSellLocked, 0, 0},
			mockSellHitsLock: {statusSellLocked, 100, 100},
		} {
			e := newEVM(t)
			venue := e.deploy(mockEmptyLockPair, common.Address{})
			tokens := []common.Address{e.deploy(kind, venue), e.deploy(mockPlain, venue)}
			e.call(venue, "setTokens", tokens[0], tokens[1])
			assert.Equal(t, want, e.probe(VenueV2Pair, venue, tokens...).at(0), kind)
		}
	})

	t.Run("a deep pair's quote, paid in full: a quote under a wei a probe's worth", func(t *testing.T) {
		t.Parallel()
		// the pair holds 100_200_000 of the token and 100 of the quote: 100_000 out takes 0.1 of a
		// wei at constant product, four times which floors to 0: the 10 wei over the estimate pay it
		e := newEVM(t)
		pm := e.deploy(mockPoolManager, common.Address{})
		venue := e.deploy(mockV2Pair, common.Address{})
		token := e.deploy(mockSellHitsLock, venue)
		quote := e.deploy(mockPlain, venue)
		e.call(token, "setBalance", venue, big.NewInt(100_200_000))
		e.call(quote, "setBalance", venue, big.NewInt(100))
		e.call(quote, "mint", pm, big.NewInt(1e18))
		e.call(venue, "setTokens", token, quote)
		assert.Equal(t, measured{statusMeasured, 100, 100}, e.probeFunded(VenueV2Pair, venue, pm, token).at(0))
	})

	t.Run("a token refusing a pair's unpaid payout: no answer by flash swap, measured bought for real", func(t *testing.T) {
		t.Parallel()
		e := newEVM(t)
		pm := e.deploy(mockPoolManager, common.Address{})
		venue := e.deploy(mockV2Pair, common.Address{})
		token := e.deploy(mockBuyRejectsUnpaid, venue)
		quote := e.deploy(mockPlain, venue)
		e.call(quote, "mint", pm, new(big.Int).Exp(big.NewInt(10), big.NewInt(30), nil))
		e.call(venue, "setTokens", token, quote)
		tokens := []common.Address{token, quote}

		flash := e.probe(VenueV2Pair, venue, tokens...)
		assert.Equal(t, measured{statusFailed, 0, 0}, flash.at(0))
		assert.Equal(t, measured{statusSellLocked, 0, 0}, flash.at(1), "the sell not run")
		got, miss, ok := resolve(tokens, flash, nil)
		assert.False(t, ok, "never a buy ban")
		assert.Nil(t, got)
		assert.Equal(t, missTransient, miss)

		funded := e.probeFunded(VenueV2Pair, venue, pm, tokens...)
		assert.Equal(t, measured{statusMeasured, 0, 0}, funded.at(0))
		got, _, ok = resolve(tokens, funded, nil)
		assert.True(t, ok)
		assert.Equal(t, &TaxInfo{}, got)
	})

	t.Run("a pair that will not sell for the quote paid: flash swap instead, the sell not run", func(t *testing.T) {
		t.Parallel()
		for name, tc := range map[string]struct {
			venueMock uint8
			eoaSource bool // the quote source is no PoolManager
			kind      uint8
			want      measured
		}{
			"underpaid, a fee sale":             {mockUnderpaidPair, false, mockSellHitsLock, measured{statusSellLocked, 100, 100}},
			"underpaid, 50 bps both ways":       {mockUnderpaidPair, false, mockTax50Bps, measured{statusSellLocked, 50, 50}},
			"underpaid, plain":                  {mockUnderpaidPair, false, mockPlain, measured{statusSellLocked, 0, 0}},
			"no getReserves to price the quote": {mockNoReservesPair, false, mockTax1Percent, measured{statusSellLocked, 100, 100}},
			"a quote source with no code":       {mockV2Pair, true, mockTax1Percent, measured{statusSellLocked, 100, 100}},
		} {
			e := newEVM(t)
			source := common.HexToAddress("0x5eed")
			if !tc.eoaSource {
				source = e.deploy(mockPoolManager, common.Address{})
			}
			venue := e.deploy(tc.venueMock, common.Address{})
			token := e.deploy(tc.kind, venue)
			quote := e.deploy(mockPlain, venue)
			e.call(quote, "mint", source, new(big.Int).Exp(big.NewInt(10), big.NewInt(30), nil))
			e.call(venue, "setTokens", token, quote)
			assert.Equal(t, tc.want, e.probeFunded(VenueV2Pair, venue, source, token).at(0), name)
		}
	})

	for venueName, v := range venues {
		t.Run(venueName, func(t *testing.T) {
			t.Parallel()
			e := newEVM(t)
			venue := e.deploy(v.mock, common.Address{})
			setup := func(kinds ...uint8) []common.Address {
				tokens := make([]common.Address, len(kinds))
				for i, kind := range kinds {
					tokens[i] = e.deploy(kind, venue)
				}
				if v.pairs {
					require.Len(t, tokens, 2)
					e.call(venue, "setTokens", tokens[0], tokens[1])
				}
				return tokens
			}
			flash := v.kind == VenueV2Pair // a pair without a quote source: by flash swap
			plain := lo.Ternary(flash, measured{statusSellLocked, 0, 0}, measured{statusMeasured, 0, 0})
			for name, tc := range cases {
				for _, order := range [][2]int{{0, 1}, {1, 0}} { // the token as token0, then as token1
					kinds := [2]uint8{}
					kinds[order[0]], kinds[order[1]] = tc.kind, mockPlain
					tokens := setup(kinds[0], kinds[1])
					res := e.probe(v.kind, venue, tokens...)
					assert.Equal(t, lo.Ternary(flash, tc.flash, tc.want), res.at(order[0]), "%s, token%d", name, order[0])
					assert.Equal(t, plain, res.at(order[1]), "%s: the other token", name)
				}
			}
			if flash { // bought for real with a plain quote from a PoolManager: unlocked for the sell
				for name, tc := range cases {
					want := tc.want
					if tc.kind == mockSellHitsLock { // the fee sale goes through the unlocked pair
						want = measured{statusMeasured, 100, 100}
					}
					for _, tokenIs0 := range []bool{true, false} {
						pm := e.deploy(mockPoolManager, common.Address{})
						token, quote := e.deploy(tc.kind, venue), e.deploy(mockPlain, venue)
						e.call(quote, "mint", pm, new(big.Int).Exp(big.NewInt(10), big.NewInt(30), nil))
						e.call(venue, "setTokens", lo.Ternary(tokenIs0, token, quote), lo.Ternary(tokenIs0, quote, token))
						assert.Equal(t, want, e.probeFunded(v.kind, venue, pm, token).at(0),
							"%s, bought for real, token0: %v", name, tokenIs0)
					}
				}
			}

			res := e.probe(v.kind, venue, setup(mockSellBurnsGas, mockTax1Percent)...)
			assert.Equal(t, lo.Ternary(flash, plain, measured{statusOutOfGas, 0, 0}), res.at(0), "a gas burner")
			assert.Equal(t, measured{lo.Ternary(flash, uint8(statusSellLocked), statusMeasured), 100, 100}, res.at(1),
				"the token after a gas burner")

			res = e.probe(v.kind, venue, setup(mockBuyBurnsGasDeeper, mockSellBurnsGas)...)
			assert.Equal(t, measured{statusOutOfGas, 0, 0}, res.at(0), "two gas burners leave the result room")
			assert.Equal(t, lo.Ternary(flash, plain, measured{statusOutOfGas, 0, 0}), res.at(1),
				"two gas burners leave the result room")
		})
	}
}
