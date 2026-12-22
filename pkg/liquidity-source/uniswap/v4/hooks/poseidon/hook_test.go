package poseidon

import (
	"math/big"
	"testing"
	"time"

	"github.com/KyberNetwork/int256"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// fixturePool is the Elysium wNVDAx/USDC Poseidon pool at block 16665533 (timestamp 1796346672): its
// slot0, liquidity and ticks read from PoolManager storage and the hook's Track at that block. The
// pool price sits ~1.9% above the mark, so selling wNVDAx closes the gap and pays the capture fee.
const fixturePool = `{"address":"0xffde9037cd09f013b7430cbae51d3b7a90ca24aab45f3c2444bce780bd45528f","exchange":"uniswap-v4-poseidon","type":"uniswap-v4","timestamp":1796346672,"reserves":["1000000000000000000000000","1000000000000"],"tokens":[{"address":"0x11265018bf2d5a99fb71efae73ad670203c1df44","decimals":18,"swappable":true},{"address":"0xb47c4c8f73f009cc0c0d3f92b388d13e293f0b65","decimals":6,"swappable":true}],"extra":"{\"liquidity\":431601574501,\"sqrtPriceX96\":982456371858493749813334,\"tickSpacing\":60,\"tick\":-225968,\"ticks\":[{\"index\":-887220,\"liquidityGross\":431601574501,\"liquidityNet\":431601574501},{\"index\":887220,\"liquidityGross\":431601574501,\"liquidityNet\":-431601574501}],\"hX\":{\"c\":{\"a\":110002,\"b0\":true,\"d0\":18,\"d1\":6,\"bf\":3000,\"mf\":100000,\"cm\":20,\"sl\":100,\"db\":50,\"ib\":100,\"ss\":60,\"cp\":5000},\"s\":{\"pm\":14737000000,\"pa\":1796042661,\"cm\":15119000000,\"ca\":1796067831},\"g\":{\"m\":15080000000,\"dk\":true,\"bd\":1173344900000,\"ak\":890284000000},\"cb\":2000,\"t\":true,\"r\":\"0x289ecea47d1342ef099c1e46a3501b74b488db22\"}}","staticExtra":"{\"0x0\":[false,false],\"fee\":8388608,\"tS\":60,\"hooks\":\"0x37b62c41d5ec37f34050dcf66c75630b104120c4\",\"uR\":\"0x0000000000000000000000000000000000000000\",\"pm2\":\"0x0000000000000000000000000000000000000000\",\"mc3\":\"0xca11bde05977b3631167028862be2a173976ca11\",\"pM\":\"0xe2e105d3f7209a9da11f83ccf3e7398a753823f1\"}","blockNumber":16665533}`

// liveCfg is the pool's config on Elysium.
var liveCfg = Config{Asset: 110002, BaseIs0: true, Dec0: 18, Dec1: 6, BaseFee: 3000, MaxFee: 100000, CalmBps: 20,
	Slope: 100, DepthBps: 50, ImbalanceBps: 100, SampleSecs: 60, CaptureBps: 5000}

// liveSqrtP is the pool's sqrt price in every live vector below.
var liveSqrtP = uint256.MustFromDecimal("982456371858493749813334")

func newFixtureSim(t *testing.T) pool.IPoolSim {
	t.Helper()
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(fixturePool), &p))
	// StaleCheck off: prices at p.Timestamp
	sim, err := pool.FactoryPoolSim(uniswapv4.DexType)(pool.FactoryParams{EntityPool: p,
		ChainID: valueobject.ChainIDElysium})
	require.NoError(t, err)
	return sim
}

func fixtureHook(t *testing.T) *Hook {
	t.Helper()
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(fixturePool), &p))
	var extra uniswapv4.ExtraU256
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	h, ok := uniswapv4.GetHook(HookAddresses[0], &uniswapv4.HookParam{HookExtra: uniswapv4.HookExtra(extra.HookExtra),
		QuoteAt: p.Timestamp})
	require.True(t, ok)
	return h.(*Hook)
}

// TestCalcAmountOut pins the simulator to a V4Quoter quoteExactInputSingle of the same pool at the same
// block (a real PoolManager swap through the deployed hook): selling wNVDAx pays fee 11150 pips, of which
// 1630 is Troy's cut taken from the USDC output; buying pays the 3000 base fee.
func TestCalcAmountOut(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmtOutIPoolSim(t, newFixtureSim(t), map[int]map[int]map[string]string{
		0: {1: {
			"1000000000000000":    "147849",
			"7000000000000000":    "887585",
			"100000000000000000":  "3953882",
			"1000000000000000000": "5161892",
		}},
		1: {0: {
			"100000":    "636519840279342",
			"700000":    "4015076245923261",
			"10000000":  "22647944486758342",
			"100000000": "33032400205733867",
		}},
	})
}

// TestCalcAmountIn: the input CalcAmtIn asks for must buy at least the requested output.
func TestCalcAmountIn(t *testing.T) {
	t.Parallel()
	sim := newFixtureSim(t)
	tokens := sim.GetTokens()
	for i, in := range []uint64{1e15, 1e5} { // wNVDAx, USDC
		quote := func(amount uint256.Int) *pool.CalcAmtOutResult {
			res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
				TokenAmountIn: pool.TokenAmt{Token: tokens[i], Amount: amount}, TokenOut: tokens[1-i]})
			require.NoError(t, err)
			return res
		}
		want := quote(*uint256.NewInt(in)).TokenAmountOut.Amount
		res, err := sim.(pool.ICalcAmtIn).CalcAmtIn(pool.CalcAmtInParams{
			TokenAmountOut: pool.TokenAmt{Token: tokens[1-i], Amount: want}, TokenIn: tokens[i]})
		require.NoError(t, err)
		got := quote(res.TokenAmountIn.Amount).TokenAmountOut.Amount
		assert.False(t, got.Lt(&want), "token%d: got %s want %s", i, &got, &want)
	}
}

// TestFixtureFee is the fixture's fee in both directions, as the hook's quoteFee reports it.
func TestFixtureFee(t *testing.T) {
	t.Parallel()
	h := fixtureHook(t)
	fee, cut := quoteFee(&h.Cfg, &h.Signals, &h.Sample, h.CutBps, h.HasTreasury, liveSqrtP, 1796346672, true)
	assert.Equal(t, uint32(11150), fee)
	assert.Equal(t, uint32(1630), cut)
	fee, cut = quoteFee(&h.Cfg, &h.Signals, &h.Sample, h.CutBps, h.HasTreasury, liveSqrtP, 1796346672, false)
	assert.Equal(t, uint32(3000), fee)
	assert.Zero(t, cut)
}

// TestLiveVectors are quoteFee(key, sellsBase) answers of the deployed hook at the pool's price, with the
// speed samples too old to count (curAt 1796067831).
func TestLiveVectors(t *testing.T) {
	t.Parallel()
	sample := Sample{PrevMark: 14737000000, PrevAt: 1796042661, CurMark: 15119000000, CurAt: 1796067831}
	for _, tc := range []struct {
		sig        Signals
		now        uint64
		gap, storm int64
		sell, buy  uint32
	}{
		{Signals{14981000000, true, 1230155400000, 1379695600000}, 1796345438, -257, -5, 14350, 3000},
		{Signals{15006000000, true, 1061241000000, 635404200000}, 1796346349, -241, 25, 13550, 3500},
		{Signals{15004000000, true, 874633900000, 1261344100000}, 1796346368, -242, -18, 13600, 3000},
	} {
		gap, storm := combine(&liveCfg, &tc.sig, &sample, liveSqrtP, tc.now)
		assert.Equal(t, tc.gap, gap.Int64())
		assert.Equal(t, tc.storm, storm.Int64())
		sell, _ := quoteFee(&liveCfg, &tc.sig, &sample, 2000, true, liveSqrtP, tc.now, true)
		buy, _ := quoteFee(&liveCfg, &tc.sig, &sample, 2000, true, liveSqrtP, tc.now, false)
		assert.Equal(t, tc.sell, sell)
		assert.Equal(t, tc.buy, buy)
	}
}

func i256(v int64) *int256.Int { return int256.NewInt(v) }

func TestFeeFor(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		cfg        Config
		gap, storm int64
		sellsBase  bool
		want       uint32
	}{
		"no signal, sell":                  {liveCfg, 0, 0, true, 3000},
		"no signal, buy":                   {liveCfg, 0, 0, false, 3000},
		"pool rich, sell closes the gap":   {liveCfg, -241, 0, true, 3000 + (241-30)*100*5000/10000},
		"pool rich, buy widens the gap":    {liveCfg, -241, 0, false, 3000},
		"pool cheap, buy closes the gap":   {liveCfg, 500, 0, false, 3000 + (500-30)*50},
		"pool cheap, sell widens the gap":  {liveCfg, 500, 0, true, 3000},
		"gap inside the base fee":          {liveCfg, -30, 0, true, 3000},
		"gap just past the base fee":       {liveCfg, -31, 0, true, 3050},
		"gap inside calm":                  {Config{BaseFee: 1000, MaxFee: 100000, CalmBps: 40, CaptureBps: 5000}, -35, 0, true, 1000},
		"gap capped at maxFee":             {liveCfg, -5000, 0, true, 100000},
		"selling storm, sell pays":         {liveCfg, 0, -120, true, 3000 + 100*100},
		"selling storm, buy does not":      {liveCfg, 0, -120, false, 3000},
		"buying storm, buy pays":           {liveCfg, 0, 120, false, 3000 + 100*100},
		"storm inside calm":                {liveCfg, 0, -20, true, 3000},
		"storm beats a smaller arb":        {liveCfg, -100, -200, true, 3000 + 180*100},
		"arb beats a smaller storm":        {liveCfg, -1000, -25, true, 3000 + 970*50},
		"storm capped at maxFee":           {liveCfg, 0, -100000, true, 100000},
		"huge gap does not overflow":       {liveCfg, -1 << 62, 0, true, 100000},
		"zero capture charges no arb part": {Config{BaseFee: 3000, MaxFee: 9000, CalmBps: 20}, -500, 0, true, 3000},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, feeFor(&tc.cfg, i256(tc.gap), i256(tc.storm), tc.sellsBase))
		})
	}
}

func TestCombine(t *testing.T) {
	t.Parallel()
	const now = 1_800_000_000
	cfg := liveCfg
	// a mark equal to the pool price: no gap, so the storm is the speed term alone
	pp, ok := poolPx(liveSqrtP, &cfg)
	require.True(t, ok)
	at := func(mark uint64) Signals { return Signals{Mark: mark} }
	for name, tc := range map[string]struct {
		sig   Signals
		s     Sample
		gap   int64
		storm int64
	}{
		"no samples": {at(pp), Sample{}, 0, 0},
		"cur a window old is the reference": {at(pp), Sample{PrevMark: pp, PrevAt: now - 200, CurMark: pp * 99 / 100,
			CurAt: now - 60}, 0, relBps64(pp, pp*99/100)},
		"cur fresher than a window: prev is the reference": {at(pp), Sample{PrevMark: pp * 98 / 100, PrevAt: now - 100,
			CurMark: pp, CurAt: now - 30}, 0, relBps64(pp, pp*98/100)},
		"reference older than three windows": {at(pp), Sample{PrevMark: pp / 2, PrevAt: now - 181, CurMark: pp,
			CurAt: now - 30}, 0, 0},
		"reference exactly three windows old": {at(pp), Sample{CurMark: pp * 98 / 100, CurAt: now - 180}, 0,
			relBps64(pp, pp*98/100)},
		"reference mark 0": {at(pp), Sample{CurMark: 0, CurAt: now - 60}, 0, 0},
		"imbalance truncates toward zero": {Signals{Mark: pp, DepthOK: true, Bid: 1230155400000, Ask: 1379695600000},
			Sample{}, 0, -5},
		"one-sided bids":    {Signals{Mark: pp, DepthOK: true, Bid: 7}, Sample{}, 0, 100},
		"empty book":        {Signals{Mark: pp, DepthOK: true}, Sample{}, 0, 0},
		"failed depth read": {Signals{Mark: pp, Bid: 7}, Sample{}, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			gap, storm := combine(&cfg, &tc.sig, &tc.s, liveSqrtP, now)
			assert.Equal(t, tc.gap, gap.Int64())
			assert.Equal(t, tc.storm, storm.Int64())
		})
	}
}

// TestSpeedMinusGap: the part of a move the pool has not followed is the gap; only the rest is storm.
func TestSpeedMinusGap(t *testing.T) {
	t.Parallel()
	const now = 1_800_000_000
	pp, _ := poolPx(liveSqrtP, &liveCfg)
	up := pp * 101 / 100 // mark 1% above the pool
	gapUp := relBps64(up, pp)
	for name, tc := range map[string]struct {
		ref   uint64
		storm int64
	}{
		"move bigger than the gap": {pp * 98 / 100, relBps64(up, pp*98/100) - gapUp},
		"move inside the gap":      {pp * 1005 / 1000, 0},
		"move against the gap":     {pp * 103 / 100, relBps64(up, pp*103/100)},
	} {
		t.Run(name, func(t *testing.T) {
			gap, storm := combine(&liveCfg, &Signals{Mark: up}, &Sample{CurMark: tc.ref, CurAt: now - 60}, liveSqrtP, now)
			assert.Equal(t, gapUp, gap.Int64())
			assert.Equal(t, tc.storm, storm.Int64())
		})
	}
	down := pp * 99 / 100
	gapDown := relBps64(down, pp)
	gap, storm := combine(&liveCfg, &Signals{Mark: down}, &Sample{CurMark: pp * 102 / 100, CurAt: now - 60}, liveSqrtP, now)
	assert.Equal(t, gapDown, gap.Int64())
	assert.Equal(t, relBps64(down, pp*102/100)-gapDown, storm.Int64())
}

func relBps64(a, b uint64) int64 {
	r := relBps(a, b)
	return r.Int64()
}

func TestPoolPx(t *testing.T) {
	t.Parallel()
	px, ok := poolPx(liveSqrtP, &liveCfg)
	require.True(t, ok)
	assert.Equal(t, uint64(15376850070), px) // ~153.77 USDC per wNVDAx

	// the same pool with the currencies swapped prices the asset the same, up to rounding
	inv := new(uint256.Int).Lsh(uint256.NewInt(1), 192)
	inv.Div(inv, liveSqrtP)
	flipped := liveCfg
	flipped.BaseIs0, flipped.Dec0, flipped.Dec1 = false, 6, 18
	pxInv, ok := poolPx(inv, &flipped)
	require.True(t, ok)
	assert.InDelta(t, float64(px), float64(pxInv), 2)

	zero, ok := poolPx(new(uint256.Int), &liveCfg)
	assert.True(t, ok)
	assert.Zero(t, zero)

	// a price past uint64 saturates; one whose product overflows drops the gap
	maxSqrt := uint256.MustFromDecimal("1461446703485210103287273052203988822378723970342")
	big0, ok := poolPx(maxSqrt, &liveCfg)
	assert.True(t, ok)
	assert.Equal(t, ^uint64(0), big0)
	flipped.Dec0 = 24
	_, ok = poolPx(maxSqrt, &flipped)
	assert.False(t, ok)
}

func TestBeforeAfterSwap(t *testing.T) {
	t.Parallel()
	h := fixtureHook(t)
	sell := &uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: uint256.NewInt(1e15),
		SqrtPriceX96: liveSqrtP}
	res, err := h.BeforeSwap(sell)
	require.NoError(t, err)
	assert.Equal(t, uniswapv4.FeeAmount(11150-1630)|uniswapv4.OverrideFeeFlag, res.SwapFee)
	assert.Zero(t, res.DeltaSpecified.Sign())
	assert.Zero(t, res.DeltaUnspecified.Sign())
	after, err := h.AfterSwap(&uniswapv4.AfterSwapParams{BeforeSwapParams: sell, AmountIn: sell.AmountSpecified,
		AmountOut: uint256.NewInt(150_000), BeforeSwapResult: res})
	require.NoError(t, err)
	assert.Equal(t, "244", after.HookFee.String()) // floor(150000 * 1630 / 1e6)
	assert.Equal(t, gasAfterSwap, after.Gas)

	// a cut that rounds to nothing mints nothing
	after, err = h.AfterSwap(&uniswapv4.AfterSwapParams{BeforeSwapParams: sell, AmountIn: sell.AmountSpecified,
		AmountOut: uint256.NewInt(613), BeforeSwapResult: res})
	require.NoError(t, err)
	assert.Zero(t, after.HookFee.Sign())

	// CalcIn grosses the output up by the cut, and AfterSwap adds nothing
	sellIn := &uniswapv4.BeforeSwapParams{ZeroForOne: true, AmountSpecified: uint256.NewInt(147849), SqrtPriceX96: liveSqrtP}
	res, err = h.BeforeSwap(sellIn)
	require.NoError(t, err)
	gross := new(big.Int).Add(sellIn.AmountSpecified.ToBig(), res.DeltaSpecified.ToBig())
	net := func(gross *big.Int) *big.Int {
		take := new(big.Int).Div(new(big.Int).Mul(gross, big.NewInt(1630)), big.NewInt(pips))
		return take.Sub(gross, take)
	}
	assert.Equal(t, sellIn.AmountSpecified.Dec(), net(gross).String())
	assert.Negative(t, net(new(big.Int).Sub(gross, big.NewInt(1))).Cmp(sellIn.AmountSpecified.ToBig())) // minimal
	after, err = h.AfterSwap(&uniswapv4.AfterSwapParams{BeforeSwapParams: sellIn, AmountIn: uint256.NewInt(1e15),
		AmountOut: sellIn.AmountSpecified, BeforeSwapResult: res})
	require.NoError(t, err)
	assert.Zero(t, after.HookFee.Sign())

	// the buy pays the base fee with no cut
	buy := &uniswapv4.BeforeSwapParams{CalcOut: true, AmountSpecified: uint256.NewInt(1e6), SqrtPriceX96: liveSqrtP}
	res, err = h.BeforeSwap(buy)
	require.NoError(t, err)
	assert.Equal(t, uniswapv4.FeeAmount(3000)|uniswapv4.OverrideFeeFlag, res.SwapFee)
	assert.Zero(t, res.SwapInfo.(*SwapInfo).Cut)
}

func TestNoMarkNoTreasury(t *testing.T) {
	t.Parallel()
	sell := &uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: uint256.NewInt(1e15),
		SqrtPriceX96: liveSqrtP}

	// a failed mark read: base fee, no cut, and the sample does not roll
	h := fixtureHook(t)
	h.Signals = Signals{DepthOK: true, Bid: 1, Ask: 1000}
	res, err := h.BeforeSwap(sell)
	require.NoError(t, err)
	assert.Equal(t, uniswapv4.FeeAmount(3000)|uniswapv4.OverrideFeeFlag, res.SwapFee)
	before := h.Sample
	h.UpdateBalance(res.SwapInfo)
	assert.Equal(t, before, h.Sample)

	// no treasury: the whole fee goes to LPs
	h = fixtureHook(t)
	h.HasTreasury = false
	res, err = h.BeforeSwap(sell)
	require.NoError(t, err)
	assert.Equal(t, uniswapv4.FeeAmount(11150)|uniswapv4.OverrideFeeFlag, res.SwapFee)
	assert.Zero(t, res.SwapInfo.(*SwapInfo).Cut)

	// an unconfigured pool cannot be quoted
	h.Cfg = Config{}
	_, err = h.BeforeSwap(sell)
	assert.ErrorIs(t, err, ErrNotConfigured)
}

// TestRoll: beforeSwap rolls the sample once per window, and a later swap in the route measures speed
// against the rolled one.
func TestRoll(t *testing.T) {
	t.Parallel()
	h := fixtureHook(t)
	clone := h.CloneState().(*Hook)
	sell := &uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true, AmountSpecified: uint256.NewInt(1e15),
		SqrtPriceX96: liveSqrtP}
	res, err := h.BeforeSwap(sell)
	require.NoError(t, err)
	h.UpdateBalance(res.SwapInfo)
	assert.Equal(t, Sample{PrevMark: 15119000000, PrevAt: 1796067831, CurMark: h.Signals.Mark, CurAt: 1796346672}, h.Sample)
	assert.NotEqual(t, h.Sample, clone.Sample, "the clone keeps its own sample")

	// within the window the sample stays
	rolled := h.Sample
	roll(&h.Cfg, &h.Sample, 1, 1796346672+59)
	assert.Equal(t, rolled, h.Sample)
	roll(&h.Cfg, &h.Sample, 1, 1796346672+60)
	assert.Equal(t, Sample{PrevMark: rolled.CurMark, PrevAt: rolled.CurAt, CurMark: 1, CurAt: 1796346672 + 60}, h.Sample)
}

func TestCutWithoutTreasuryOrSurcharge(t *testing.T) {
	t.Parallel()
	sig := Signals{Mark: 15080000000}
	_, cut := quoteFee(&liveCfg, &sig, &Sample{}, 5000, true, liveSqrtP, 0, false) // base fee only
	assert.Zero(t, cut)
	fee, cut := quoteFee(&liveCfg, &sig, &Sample{}, 5000, true, liveSqrtP, 0, true)
	assert.Equal(t, (fee-liveCfg.BaseFee)/2, cut)
}

// Route finding must refuse a snapshot it can no longer price: every feed push can raise the fee.
func TestStaleSnapshotRejected(t *testing.T) {
	h, ok := uniswapv4.GetHook(HookAddresses[0], &uniswapv4.HookParam{StaleCheck: true,
		TrackedAt: time.Now().Unix() - maxAgeSecs - 1})
	require.True(t, ok)
	_, err := h.BeforeSwap(&uniswapv4.BeforeSwapParams{})
	assert.ErrorIs(t, err, ErrStale)
}

// A feed that just expired charges the base fee, but one push restores the arbitrage fee, so route
// finding keeps charging from the last tick for a while. Indexing prices the chain state as is.
func TestExpiredFeedKeepsLastTick(t *testing.T) {
	h := fixtureHook(t)
	sqrtP := uint256.MustFromDecimal("982456371858493749813334")
	const now = 1796346672
	withMark, _, _, _ := h.fee(sqrtP, true, now)
	require.Greater(t, withMark, h.Cfg.BaseFee)

	h.Last, h.Signals = h.Signals, Signals{}
	for _, c := range []struct {
		staleCheck bool
		lastAt     uint64
		want       uint32
	}{{true, now - 60, withMark}, {true, now - lastTickSecs - 1, h.Cfg.BaseFee}, {false, now - 60, h.Cfg.BaseFee}} {
		h.staleCheck, h.LastAt = c.staleCheck, c.lastAt
		fee, _, _, _ := h.fee(sqrtP, true, now)
		assert.Equal(t, c.want, fee, "%+v", c)
	}
}

// The speed sample in use changes while a swap waits to land: route finding charges the worse of the two.
func TestWorstFeeOverLandingWindow(t *testing.T) {
	h := fixtureHook(t)
	sqrtP := uint256.MustFromDecimal("982456371858493749813334")
	const now = 1796346672
	// the next roll drops the flat old sample for one 3% away, so the storm fee rises inside the window
	h.Sample = Sample{PrevMark: h.Signals.Mark, PrevAt: now - 100, CurMark: h.Signals.Mark * 97 / 100,
		CurAt: now - uint64(h.Cfg.SampleSecs) + 10}
	var rose bool
	for _, sellsBase := range []bool{true, false} {
		early, _, _, _ := h.fee(sqrtP, sellsBase, now)
		late, _, _, _ := h.fee(sqrtP, sellsBase, now+landingSecs)
		h.staleCheck = true
		worst, _, _, _ := h.fee(sqrtP, sellsBase, now)
		h.staleCheck = false
		assert.Equal(t, max(early, late), worst)
		rose = rose || late > early
	}
	assert.True(t, rose, "the case must be one where quoting at now alone would undercharge")
}
