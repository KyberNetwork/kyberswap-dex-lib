package troymintprop

import (
	"math/big"
	"testing"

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

// fixturePool is Elysium's USDC/eNVDA Troy Mint market at block 16665695 (timestamp 1796346689, a
// Friday 01:11 UTC: the US session is closed, so the spread is 80 bps): mark 150.80, float 20.009934
// USDC, nothing outstanding, maxSwapQuote 100 USDC, maxBlockQuote 250 USDC, maxSupply ~3.18 eNVDA.
const fixturePool = `{"address":"0x1c37d19f4304ea5289ab3bfa555acebef91d17595289273ca06ce6aa301f3020","exchange":"uniswap-v4-troymintprop","type":"uniswap-v4","timestamp":1796346689,"reserves":["20000000","3000000000000000000"],"tokens":[{"address":"0xb47c4c8f73f009cc0c0d3f92b388d13e293f0b65","decimals":6,"swappable":true},{"address":"0xe4953c5802ed0a29d55ceec6cfa0721d00c024ef","decimals":18,"swappable":true}],"extra":"{\"liquidity\":0,\"sqrtPriceX96\":79228162514264337593543950336,\"tickSpacing\":60,\"tick\":0,\"ticks\":null,\"hX\":{\"mk\":{\"a\":110002,\"t0\":false,\"td\":18,\"qd\":6,\"ob\":20,\"cb\":80,\"p\":false,\"s\":true,\"ms\":\"100000000\",\"mb\":\"250000000\",\"mx\":\"3181471112242300839\"},\"st\":{\"m\":15080000000,\"me\":1796346697,\"tc\":2000,\"om\":870,\"cm\":1260,\"bu\":\"0\",\"o\":\"0\",\"f\":\"20009934\"},\"fd\":\"0x289ecea47d1342ef099c1e46a3501b74b488db22\",\"v\":\"0xcd38eb2cb9d7d314b5fdbd9fc739a946968fe7f6\",\"tk\":\"0xe4953c5802ed0a29d55ceec6cfa0721d00c024ef\"}}","staticExtra":"{\"0x0\":[false,false],\"fee\":0,\"tS\":60,\"hooks\":\"0xdae7d38a1793943f08a39908339d69150f6ea888\",\"uR\":\"0x0000000000000000000000000000000000000000\",\"pm2\":\"0x0000000000000000000000000000000000000000\",\"mc3\":\"0xca11bde05977b3631167028862be2a173976ca11\",\"pM\":\"0xe2e105d3f7209a9da11f83ccf3e7398a753823f1\"}","blockNumber":16665695}`

const (
	fixtureTs  = 1796346689
	mondayOpen = 1796050800 // Monday 2026-11-30 15:00 UTC
)

func fixtureEntity(t *testing.T) entity.Pool {
	t.Helper()
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(fixturePool), &p))
	return p
}

func newFixtureSim(t *testing.T) pool.IPoolSim {
	t.Helper()
	// StaleCheck off: prices at p.Timestamp
	sim, err := pool.FactoryPoolSim(uniswapv4.DexType)(pool.FactoryParams{EntityPool: fixtureEntity(t),
		ChainID: valueobject.ChainIDElysium})
	require.NoError(t, err)
	return sim
}

func fixtureHook(t *testing.T, staleCheck bool) *Hook {
	t.Helper()
	p := fixtureEntity(t)
	var extra uniswapv4.ExtraU256
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	h, ok := uniswapv4.GetHook(HookAddresses[0], &uniswapv4.HookParam{HookExtra: uniswapv4.HookExtra(extra.HookExtra),
		StaleCheck: staleCheck, QuoteAt: p.Timestamp})
	require.True(t, ok)
	return h.(*Hook)
}

// TestCalcAmountOut pins the simulator to a V4Quoter quoteExactInputSingle of the market at the same block
// (a real PoolManager swap through the deployed hook), which also matched quote(key, buy, true, amount).
// The last sell needs 29.9 USDC from a 20.0 USDC float and reverts on-chain too.
func TestCalcAmountOut(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmtOutIPoolSim(t, newFixtureSim(t), map[int]map[int]map[string]string{
		0: {1: { // buy eNVDA with USDC
			"1000000":   "6578670371773820",
			"3000000":   "19736011115321460",
			"50000000":  "328933518588691002",
			"99000000":  "651288366805608184",
			"400000000": "",
			"0":         "",
		}},
		1: {0: { // sell eNVDA for USDC
			"1000000000000000":   "149593",
			"20000000000000000":  "2991872",
			"100000000000000000": "14959360",
			"200000000000000000": "",
			"1000000000":         "",
		}},
	})
}

// TestCalcAmountIn: CalcAmtIn's input is the smallest one buying the requested output, both ways.
func TestCalcAmountIn(t *testing.T) {
	t.Parallel()
	sim := newFixtureSim(t)
	tokens := sim.GetTokens()
	for i, ins := range [2][]uint64{{1e6, 3e6, 99e6, 12345678}, {1e15, 2e16, 1e17, 123456789012345}} {
		quote := func(amount *uint256.Int) *uint256.Int {
			res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
				TokenAmountIn: pool.TokenAmt{Token: tokens[i], Amount: *amount}, TokenOut: tokens[1-i]})
			if err != nil {
				return new(uint256.Int)
			}
			return &res.TokenAmountOut.Amount
		}
		for _, in := range ins {
			want := quote(uint256.NewInt(in))
			res, err := sim.(pool.ICalcAmtIn).CalcAmtIn(pool.CalcAmtInParams{
				TokenAmountOut: pool.TokenAmt{Token: tokens[1-i], Amount: *want}, TokenIn: tokens[i]})
			require.NoError(t, err)
			got := &res.TokenAmountIn.Amount
			assert.False(t, quote(got).Lt(want), "token%d in %d", i, in)
			assert.True(t, quote(new(uint256.Int).SubUint64(got, 1)).Lt(want), "token%d in %d not minimal", i, in)
		}
	}
}

// TestBlockCap: three 99 USDC buys in one block pass the 100 USDC swap cap but not the 250 USDC block cap.
func TestBlockCap(t *testing.T) {
	t.Parallel()
	sim := newFixtureSim(t)
	tokens := sim.GetTokens()
	in := pool.TokenAmt{Token: tokens[0], Amount: *uint256.NewInt(99_000_000)}
	for i := range 3 {
		res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: in, TokenOut: tokens[1]})
		if i == 2 {
			assert.ErrorIs(t, err, ErrBlockCapHit)
			return
		}
		require.NoError(t, err)
		assert.Equal(t, "651288366805608184", res.TokenAmountOut.Amount.Dec())
		sim.UpdateState(pool.UpdateStateParams{TokenAmountIn: in, TokenAmountOut: *res.TokenAmountOut,
			SwapInfo: res.SwapInfo})
	}
}

func TestSupplyCap(t *testing.T) {
	t.Parallel()
	h := fixtureHook(t, false)
	h.Market.MaxBlockQuote.Clear()
	in := uint256.NewInt(99_000_000)
	for range 4 { // 4 x ~0.651 eNVDA = 2.605 <= 3.181
		tr, err := h.quote(true, in, fixtureTs)
		require.NoError(t, err)
		h.State.apply(tr)
	}
	_, err := h.quote(true, in, fixtureTs) // 3.256 > 3.181
	assert.ErrorIs(t, err, ErrSupplyCapHit)
	// a sell is never supply-capped, and frees supply
	tr, err := h.quote(false, uint256.NewInt(1e17), fixtureTs)
	require.NoError(t, err)
	h.State.apply(tr)
	_, err = h.quote(true, in, fixtureTs)
	assert.NoError(t, err)
}

func TestReverts(t *testing.T) {
	t.Parallel()
	in := uint256.NewInt(1_000_000)
	for name, tc := range map[string]struct {
		edit func(h *Hook)
		want error
	}{
		"not registered": {func(h *Hook) { h.Market.Set = false }, ErrNotRegistered},
		"paused":         {func(h *Hook) { h.Market.Paused = true }, ErrMarketPaused},
		"stale mark":     {func(h *Hook) { h.State.Mark = 0 }, ErrStalePrice},
		"block cap used": {func(h *Hook) { h.State.BlockUsed.SetUint64(249_500_000) }, ErrBlockCapHit},
		"supply full":    {func(h *Hook) { h.State.Outstanding.Set(&h.Market.MaxSupply) }, ErrSupplyCapHit},
		"no block cap":   {func(h *Hook) { h.Market.MaxBlockQuote.Clear(); h.State.BlockUsed.SetUint64(1e12) }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			h := fixtureHook(t, false)
			tc.edit(h)
			_, err := h.quote(true, in, fixtureTs)
			if tc.want == nil {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, tc.want)
			}
		})
	}
}

// TestStaleCheck: route finding refuses a mark the feed drops (tick time + maxAge, less a margin);
// indexing (StaleCheck off) prices at the snapshot time and never refuses on age.
func TestStaleCheck(t *testing.T) {
	t.Parallel()
	in := uint256.NewInt(1_000_000)
	h := fixtureHook(t, true)
	expiry := h.State.MarkExpiry // 1796346697
	_, err := h.quote(true, in, expiry-staleMarginSecs)
	assert.NoError(t, err)
	_, err = h.quote(true, in, expiry-staleMarginSecs+1)
	assert.ErrorIs(t, err, ErrStalePrice)
	h.State.MarkExpiry = 0 // a feed without ticks/maxAge: unknown freshness
	_, err = h.quote(true, in, fixtureTs)
	assert.ErrorIs(t, err, ErrStalePrice)

	h = fixtureHook(t, false)
	_, err = h.quote(true, in, expiry+3600)
	assert.NoError(t, err)
}

func TestSession(t *testing.T) {
	t.Parallel()
	for ts, open := range map[uint64]bool{
		mondayOpen:               true,
		mondayOpen - 30*60:       true,  // 14:30
		mondayOpen - 30*60 - 1:   false, // 14:29:59
		mondayOpen + 6*3600 - 1:  true,  // 20:59:59
		mondayOpen + 6*3600:      false, // 21:00
		mondayOpen + 4*86400:     true,  // Friday 15:00
		mondayOpen + 5*86400:     false, // Saturday
		mondayOpen - 86400:       false, // Sunday
		fixtureTs:                false, // Friday 01:11
		mondayOpen + 86400 + 600: true,
	} {
		assert.Equal(t, open, isOpen(ts, 870, 1260), "ts %d", ts)
	}

	// the open session's tighter spread: tokens = floor(q * 1e8 * 1e4 * 1e18 / (mark * (1e4 + s) * 1e6))
	h := fixtureHook(t, false)
	for ts, spread := range map[uint64]int64{mondayOpen: 20, fixtureTs: 80} {
		tr, err := h.quote(true, uint256.NewInt(1_000_000), ts)
		require.NoError(t, err)
		want := new(big.Int).Mul(big.NewInt(1_000_000), new(big.Int).Exp(big.NewInt(10), big.NewInt(30), nil))
		want.Div(want, new(big.Int).Mul(big.NewInt(15080000000*(10_000+spread)), big.NewInt(1e6)))
		assert.Equal(t, want.String(), tr.tokens.Dec(), "spread %d", spread)
	}
}

// TestRounding: every rounding favours the vault, and Troy's cut is its share of the spread.
func TestRounding(t *testing.T) {
	t.Parallel()
	h := fixtureHook(t, false)
	// sell 1e15 wei: quote = floor(1e15 * 15080000000 * 9920 * 1e6 / (1e8 * 1e4 * 1e18)) = 149593
	tr, err := h.quote(false, uint256.NewInt(1e15), fixtureTs)
	require.NoError(t, err)
	assert.Equal(t, "149593", tr.quoteAmt.Dec())
	assert.Equal(t, "150800", tr.mid.Dec())                               // the notional at mark
	assert.Equal(t, uint64((150800-149593)*2000/10_000), tr.cut.Uint64()) // 241
	// buy 1 USDC: the spread is what the buyer pays above the notional of what he gets
	tr, err = h.quote(true, uint256.NewInt(1_000_000), fixtureTs)
	require.NoError(t, err)
	assert.Equal(t, "992063", tr.mid.Dec())
	assert.Equal(t, uint64((1_000_000-992063)*2000/10_000), tr.cut.Uint64())
}

// TestUpdateBalance: a buy books the input less the cut to the float and mints; a sell pays the
// output and the cut from the float and burns; both use the block's cap.
func TestUpdateBalance(t *testing.T) {
	t.Parallel()
	h := fixtureHook(t, false)
	clone := h.CloneState().(*Hook)

	res, err := h.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: true,
		AmountSpecified: uint256.NewInt(10_000_000)})
	require.NoError(t, err)
	assert.Equal(t, "10000000", res.DeltaSpecified.Dec())
	info := res.SwapInfo.(*SwapInfo)
	assert.Equal(t, info.Tokens.Dec(), new(uint256.Int).Neg(res.DeltaUnspecified).Dec())
	assert.Equal(t, gasBuy, res.Gas)
	h.UpdateBalance(info)
	float := uint256.NewInt(20009934)
	float.Add(float, &info.QuoteAmt).Sub(float, &info.Cut)
	assert.Equal(t, float.Dec(), h.State.Float.Dec())
	assert.Equal(t, info.Tokens.Dec(), h.State.Outstanding.Dec())
	assert.Equal(t, info.Mid.Dec(), h.State.BlockUsed.Dec())
	assert.Equal(t, "20009934", clone.State.Float.Dec(), "the clone keeps its own state")

	res, err = h.BeforeSwap(&uniswapv4.BeforeSwapParams{CalcOut: true, ZeroForOne: false,
		AmountSpecified: &info.Tokens})
	require.NoError(t, err)
	sell := res.SwapInfo.(*SwapInfo)
	assert.Equal(t, gasSell, res.Gas)
	h.UpdateBalance(sell)
	float.Sub(float, &sell.QuoteAmt).Sub(float, &sell.Cut)
	assert.Equal(t, float.Dec(), h.State.Float.Dec())
	assert.True(t, h.State.Outstanding.IsZero())
	blockUsed := new(uint256.Int).Add(&info.Mid, &sell.Mid)
	assert.Equal(t, blockUsed.Dec(), h.State.BlockUsed.Dec())

	// CalcIn gives the minimal input for the output, through the same exact-in pricing
	out := uint256.NewInt(6578670371773820)
	res, err = h.BeforeSwap(&uniswapv4.BeforeSwapParams{ZeroForOne: true, AmountSpecified: out})
	require.NoError(t, err)
	assert.Equal(t, "1000000", res.DeltaUnspecified.Dec())
	assert.Equal(t, out.Dec(), new(uint256.Int).Neg(res.DeltaSpecified).Dec())
}

func TestGetReserves(t *testing.T) {
	t.Parallel()
	h := fixtureHook(t, false)
	r, err := h.GetReserves(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, entity.PoolReserves{"20009934", "3181471112242300839"}, r) // USDC float, eNVDA left to mint
	h.Market.MaxSupply.Clear()
	r, err = h.GetReserves(t.Context(), nil)
	require.NoError(t, err)
	assert.Equal(t, "20009934", r[0])
	assert.Equal(t, "132691870026525198", r[1]) // what the float buys at mark
}

// TestSessionTurn: route finding quotes the wider spread while the swap could still see it, on either
// side of the open and the close.
func TestSessionTurn(t *testing.T) {
	t.Parallel()
	h := fixtureHook(t, true)
	h.State.MarkExpiry = mondayOpen + 7*3600
	open, shut := uint64(mondayOpen-30*60), uint64(mondayOpen+6*3600) // 14:30 and 21:00
	for now, spread := range map[uint64]uint64{
		open + clockLagSecs - 1: 80, // block.timestamp may still be before the open
		open + clockLagSecs:     20,
		shut - landingSecs - 1:  20,
		shut - landingSecs:      80, // may land after the close
	} {
		assert.Equal(t, spread, spreadAt(&h.Market, &h.State, h.worstTime(now)), "now %d", now)
	}
}
