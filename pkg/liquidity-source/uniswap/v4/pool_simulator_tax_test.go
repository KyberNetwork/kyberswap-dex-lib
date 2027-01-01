package uniswapv4

import (
	"math/big"
	"strings"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	taxPoolUSDC    = "0xaf88d065e77c8cc2239327c5edb3a432268e5831"
	taxPoolMPendle = "0xb688ba096b7bb75d7841e47163cd12d18b36a5bf"
	// a no-hook Arbitrum pool, the one TestPoolSimulator_CalcAmountIn quotes
	taxPoolJSON = `{"address":"0x9969d64e96abcfec89bb3816ddd6fbad39e5f510e35c49ca04cbb9ba9b6cab65","swapFee":990000,"exchange":"uniswap-v4","type":"uniswap-v4","timestamp":1764066577,"reserves":["30346","39055449087309741"],"tokens":[{"address":"0xaf88d065e77c8cc2239327c5edb3a432268e5831","symbol":"USDC","decimals":6,"swappable":true},{"address":"0xb688ba096b7bb75d7841e47163cd12d18b36a5bf","symbol":"mPendle","decimals":18,"swappable":true}],"extra":"{\"liquidity\":34426962013,\"sqrtPriceX96\":89879887344939541440282565011026845,\"tickSpacing\":19800,\"tick\":278847,\"ticks\":[{\"index\":-871200,\"liquidityGross\":34426962013,\"liquidityNet\":34426962013},{\"index\":871200,\"liquidityGross\":34426962013,\"liquidityNet\":-34426962013}]}","staticExtra":"{\"0x0\":[false,false],\"fee\":990000,\"tS\":19800,\"hooks\":\"0x0000000000000000000000000000000000000000\",\"uR\":\"0xa51afafe0263b40edaef0df8781ea9aa03e381a3\",\"pm2\":\"0x000000000022d473030f116ddee9f6b43ac78ba3\",\"mc3\":\"0xca11bde05977b3631167028862be2a173976ca11\"}","blockNumber":403938805}`
)

// taxPool is the fixture pool with taxInfo (a JSON TaxInfo, "" for none) set in its Extra.
func taxPool(t *testing.T, taxInfo string) *PoolSimulator {
	t.Helper()
	return taxPoolOf(t, taxPoolJSON, taxInfo)
}

func taxPoolOf(t *testing.T, poolJSON, taxInfo string) *PoolSimulator {
	t.Helper()
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(poolJSON), &p))
	if taxInfo != "" {
		p.Extra = strings.TrimSuffix(p.Extra, "}") + `,"tT":` + taxInfo + `}`
	}
	sim, err := NewPoolSimulator(p, valueobject.ChainIDArbitrumOne)
	require.NoError(t, err)
	return sim
}

// mPendle taxes 3% into the PoolManager (sell) and 1% out of it (buy).
const mPendleTaxed = `{"token":"` + taxPoolMPendle + `","buyTax":"100","sellTax":"300","pv":2}`

func less(amount *big.Int, bps int64) *big.Int { // amount - floor(amount*bps/10000), as the token takes it
	tax := new(big.Int).Div(new(big.Int).Mul(amount, big.NewInt(bps)), big.NewInt(10000))
	return new(big.Int).Sub(amount, tax)
}

func quote(t *testing.T, sim *PoolSimulator, tokenIn string, amountIn *big.Int, tokenOut string) *pool.CalcAmountOutResult {
	t.Helper()
	res, err := nativeOut(sim, pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: amountIn}, TokenOut: tokenOut})
	require.NoError(t, err)
	return res
}

// TestTaxedPool_SellTax: a sell-taxed input swaps what the PoolManager credits, the input less 3%.
func TestTaxedPool_SellTax(t *testing.T) {
	t.Parallel()
	amountIn := big.NewInt(1e15)
	got := quote(t, taxPool(t, mPendleTaxed), taxPoolMPendle, amountIn, taxPoolUSDC)
	want := quote(t, taxPool(t, ""), taxPoolMPendle, less(amountIn, 300), taxPoolUSDC)

	assert.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount, "USDC out is untaxed")
	assert.Equal(t, big.NewInt(1e15), amountIn, "the input is left as it was")
	si := got.SwapInfo.(SwapInfo)
	assert.Equal(t, less(amountIn, 300), si.EffectiveAmountIn)
	assert.Equal(t, want.TokenAmountOut.Amount, si.GrossAmountOut)
}

// TestTaxedPool_BuyTax: a buy-taxed output reaches the swapper less 1% of what take pays out.
func TestTaxedPool_BuyTax(t *testing.T) {
	t.Parallel()
	amountIn := big.NewInt(1_000_000)
	got := quote(t, taxPool(t, mPendleTaxed), taxPoolUSDC, amountIn, taxPoolMPendle)
	gross := quote(t, taxPool(t, ""), taxPoolUSDC, amountIn, taxPoolMPendle).TokenAmountOut.Amount

	assert.Equal(t, less(gross, 100), got.TokenAmountOut.Amount)
	si := got.SwapInfo.(SwapInfo)
	assert.Equal(t, amountIn, si.EffectiveAmountIn)
	assert.Equal(t, gross, si.GrossAmountOut)
}

// TestUntaxedPoolQuotesAsBefore: a pool known untaxed, or taxed on a token it does not hold, quotes
// exactly what a pool without TaxInfo does, without the tax amounts in its SwapInfo.
func TestUntaxedPoolQuotesAsBefore(t *testing.T) {
	t.Parallel()
	for _, taxInfo := range []string{
		`{"checked":true,"taxCheckVersion":1}`,
		`{"token":"0x0000000000000000000000000000000000000001","buyTax":"100","sellTax":"100","pv":2}`,
	} {
		for tokenIn, amountIn := range map[string]*big.Int{taxPoolUSDC: big.NewInt(1_000_000),
			taxPoolMPendle: big.NewInt(1e15)} {
			tokenOut := map[string]string{taxPoolUSDC: taxPoolMPendle, taxPoolMPendle: taxPoolUSDC}[tokenIn]
			got := quote(t, taxPool(t, taxInfo), tokenIn, amountIn, tokenOut)
			want := quote(t, taxPool(t, ""), tokenIn, amountIn, tokenOut)
			assert.Equal(t, want, got, taxInfo)
			assert.Nil(t, got.SwapInfo.(SwapInfo).EffectiveAmountIn)
		}
	}
}

// TestTaxedPool_CalcAmountIn: exact-out inverts exact-in with the tax on either side.
func TestTaxedPool_CalcAmountIn(t *testing.T) {
	t.Parallel()
	sim := taxPool(t, mPendleTaxed)
	for _, tc := range []struct {
		in, out  string
		amountIn int64
	}{{taxPoolMPendle, taxPoolUSDC, 1e15}, {taxPoolUSDC, taxPoolMPendle, 1_000_000}} {
		quote, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: tc.in, Amount: *uint256.NewInt(uint64(tc.amountIn))},
			TokenOut:      tc.out,
		})
		require.NoError(t, err)
		result, err := sim.CalcAmtIn(pool.CalcAmtInParams{TokenIn: tc.in, TokenAmountOut: *quote.TokenAmountOut})
		require.NoError(t, err)
		round, err := sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: *result.TokenAmountIn, TokenOut: tc.out})
		require.NoError(t, err)
		require.False(t, round.TokenAmountOut.Amount.Lt(&quote.TokenAmountOut.Amount))
	}
}

// TestTaxedPool_WholeAmountTaxed: a token stored at 100%, as an older record is for a sell that
// reverted in the probe, never fails a quote: that side is quoted as untaxed.
func TestTaxedPool_WholeAmountTaxed(t *testing.T) {
	t.Parallel()
	sim := taxPool(t, `{"token":"`+taxPoolMPendle+`","buyTax":"0","sellTax":"10000","pv":2}`)

	untaxed := taxPool(t, `{}`)
	in := pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: taxPoolMPendle, Amount: big.NewInt(1e15)}, TokenOut: taxPoolUSDC}
	got, err := nativeOut(sim, in)
	require.NoError(t, err)
	want, err := nativeOut(untaxed, in)
	require.NoError(t, err)
	assert.Equal(t, want.TokenAmountOut, got.TokenAmountOut)
	out := pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: taxPoolUSDC, Amount: big.NewInt(100)}, TokenIn: taxPoolMPendle}
	gotIn, err := testutil.CalcAmountInNative(sim, out)
	require.NoError(t, err)
	wantIn, err := testutil.CalcAmountInNative(untaxed, out)
	require.NoError(t, err)
	assert.Equal(t, wantIn.TokenAmountIn, gotIn.TokenAmountIn)

	quote(t, sim, taxPoolUSDC, big.NewInt(1_000_000), taxPoolMPendle)
}

// TestTaxedPool_UpdateBalance: the pool moves by the PoolManager-side amounts, as an untaxed pool
// swapping the credited amount does: the input net of the sell tax, the output before the buy tax.
func TestTaxedPool_UpdateBalance(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tokenIn, tokenOut  string
		amountIn, credited *big.Int
	}{
		{taxPoolMPendle, taxPoolUSDC, big.NewInt(1e15), less(big.NewInt(1e15), 300)},
		{taxPoolUSDC, taxPoolMPendle, big.NewInt(1_000_000), big.NewInt(1_000_000)},
	} {
		taxed, untaxed := taxPool(t, mPendleTaxed), taxPool(t, "")

		got := quote(t, taxed, tc.tokenIn, tc.amountIn, tc.tokenOut)
		taxed.UpdateState(pool.UpdateStateParams{
			TokenAmountIn: pool.TokenAmt{Token: tc.tokenIn, Amount: *uint256.MustFromBig(tc.amountIn)}, TokenAmountOut: pool.TokenAmt{Token: got.TokenAmountOut.Token, Amount: *uint256.MustFromBig(got.TokenAmountOut.Amount)}, SwapInfo: got.SwapInfo})

		want := quote(t, untaxed, tc.tokenIn, tc.credited, tc.tokenOut)
		untaxed.UpdateState(pool.UpdateStateParams{
			TokenAmountIn: pool.TokenAmt{Token: tc.tokenIn, Amount: *uint256.MustFromBig(tc.credited)}, TokenAmountOut: pool.TokenAmt{Token: want.TokenAmountOut.Token, Amount: *uint256.MustFromBig(want.TokenAmountOut.Amount)}, SwapInfo: want.SwapInfo})

		assert.Equal(t, untaxed.Info.Reserves, taxed.Info.Reserves, tc.tokenIn)
		assert.Equal(t, untaxed.V3Pool.SqrtRatioX96, taxed.V3Pool.SqrtRatioX96, tc.tokenIn)
	}
}

// TestTaxedPool_CalcAmountInIsMinimal: the input CalcAmountIn returns covers the output, and one
// wei less does not, with the tax on either side of either token. A wei of USDC is worth ~1e12 wei
// of mPendle, so only a taxed USDC shows a gross-up a wei too high on the output side.
func TestTaxedPool_CalcAmountInIsMinimal(t *testing.T) {
	t.Parallel()
	usdcTaxed := `{"token":"` + taxPoolUSDC + `","buyTax":"100","sellTax":"300","pv":2}`
	for _, tc := range []struct {
		taxInfo           string
		tokenIn, tokenOut string
		amountsOut        []int64
	}{
		{mPendleTaxed, taxPoolMPendle, taxPoolUSDC, []int64{1, 7, 100, 999, 12_345}},
		{mPendleTaxed, taxPoolUSDC, taxPoolMPendle, []int64{1, 1e9, 123_456_789_012, 1e13, 3e14}},
		{usdcTaxed, taxPoolMPendle, taxPoolUSDC, []int64{1, 7, 100, 999, 12_345}},
		{usdcTaxed, taxPoolUSDC, taxPoolMPendle, []int64{1, 1e9, 123_456_789_012, 1e13, 3e14}},
	} {
		sim := taxPool(t, tc.taxInfo)
		for _, out := range tc.amountsOut {
			amountOut := big.NewInt(out)
			res, err := testutil.CalcAmountInNative(sim, pool.CalcAmountInParams{
				TokenAmountOut: pool.TokenAmount{Token: tc.tokenOut, Amount: amountOut}, TokenIn: tc.tokenIn})
			require.NoError(t, err, "%s out %d", tc.tokenOut, out)
			require.NotNil(t, res.SwapInfo.(SwapInfo).EffectiveAmountIn, "taxed path")
			amountIn := res.TokenAmountIn.Amount

			got := quote(t, sim, tc.tokenIn, amountIn, tc.tokenOut).TokenAmountOut.Amount
			assert.True(t, got.Cmp(amountOut) >= 0, "%s out %d: %s in gives %s", tc.tokenOut, out, amountIn, got)

			less1, err := nativeOut(sim, pool.CalcAmountOutParams{TokenOut: tc.tokenOut,
				TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: new(big.Int).Sub(amountIn, big.NewInt(1))}})
			if err == nil {
				assert.True(t, less1.TokenAmountOut.Amount.Cmp(amountOut) < 0, "%s out %d: %s in is not the least",
					tc.tokenOut, out, amountIn)
			}
		}
	}
}

// TestTaxedPool_PartialFill: past what the pool can fill, the tax is priced on the part filled, the
// least input for the most output: more asked for never costs less, what exact-out returns exact-in
// gives, and the pool moves by what it filled, not by what was offered.
func TestTaxedPool_PartialFill(t *testing.T) {
	t.Parallel()
	usdcTaxed := `{"token":"` + taxPoolUSDC + `","buyTax":"1000","sellTax":"300","nC":1,"cI":3600,"pv":2}`
	for name, tc := range map[string]struct{ taxInfo, tokenIn, tokenOut string }{
		"output taxed": {usdcTaxed, taxPoolMPendle, taxPoolUSDC},
		"input taxed":  {mPendleTaxed, taxPoolMPendle, taxPoolUSDC},
	} {
		// liquidity up to the last price there is, which a swap stops at, and reserves past its output
		sim := taxPoolOf(t, strings.NewReplacer("871200", "887272", ":19800", ":1", `"30346"`, `"3034600"`).
			Replace(taxPoolJSON), tc.taxInfo)
		full := new(big.Int).Exp(big.NewInt(10), big.NewInt(36), nil)
		exactIn, err := nativeOut(sim, pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: full}, TokenOut: tc.tokenOut})
		require.NoError(t, err, name)
		require.Positive(t, exactIn.RemainingTokenAmountIn.Amount.Sign(), "%s: filled in part", name)
		most := exactIn.TokenAmountOut.Amount

		last := new(big.Int)
		for _, pct := range []int64{80, 89, 91, 95, 99, 100, 105, 200} {
			out := new(big.Int).Div(new(big.Int).Mul(most, big.NewInt(pct)), big.NewInt(100))
			res, err := testutil.CalcAmountInNative(sim, pool.CalcAmountInParams{
				TokenAmountOut: pool.TokenAmount{Token: tc.tokenOut, Amount: out}, TokenIn: tc.tokenIn})
			require.NoError(t, err, "%s %d%%", name, pct)
			in := res.TokenAmountIn.Amount
			assert.GreaterOrEqual(t, in.Cmp(last), 0, "%s: %d%% costs less than a smaller output", name, pct)
			last = in
			filled := new(big.Int).Set(out)
			if left := res.RemainingTokenAmountOut; left != nil && left.Amount != nil {
				filled.Sub(filled, left.Amount)
			}
			assert.Equal(t, pct > 100, filled.Cmp(out) < 0, "%s %d%%: %s of %s filled", name, pct, filled, out)
			got := quote(t, sim, tc.tokenIn, in, tc.tokenOut)
			assert.GreaterOrEqual(t, got.TokenAmountOut.Amount.Cmp(filled), 0, "%s %d%%: the round trip", name, pct)
		}

		// the same swap, offered exactly: the same output, reserves and price
		used := new(big.Int).Sub(full, exactIn.RemainingTokenAmountIn.Amount)
		exact := quote(t, sim, tc.tokenIn, used, tc.tokenOut)
		assert.Equal(t, most, exact.TokenAmountOut.Amount, name)
		after := func(in *big.Int, res *pool.CalcAmountOutResult) *PoolSimulator {
			s := sim.CloneState().(*PoolSimulator)
			s.UpdateState(pool.UpdateStateParams{TokenAmountIn: pool.TokenAmt{Token: tc.tokenIn, Amount: *uint256.MustFromBig(in)}, TokenAmountOut: pool.TokenAmt{Token: res.TokenAmountOut.Token, Amount: *uint256.MustFromBig(res.TokenAmountOut.Amount)}, SwapInfo: res.SwapInfo})
			return s
		}
		a, b := after(full, exactIn), after(used, exact)
		assert.Equal(t, b.Info.Reserves, a.Info.Reserves, name)
		assert.Equal(t, b.V3Pool.SqrtRatioX96, a.V3Pool.SqrtRatioX96, name)
	}
}

// TestTaxedPool_HugeAmount: an amount no V4 swap can move is an error, the tax math never wrapping
// into a small amount the pool could quote.
func TestTaxedPool_HugeAmount(t *testing.T) {
	t.Parallel()
	sim := taxPool(t, mPendleTaxed)
	huge := new(big.Int).Lsh(big.NewInt(1), 250)
	_, err := nativeOut(sim, pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: taxPoolMPendle, Amount: huge}, TokenOut: taxPoolUSDC})
	assert.Error(t, err)
	_, err = testutil.CalcAmountInNative(sim, pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: taxPoolMPendle, Amount: huge}, TokenIn: taxPoolUSDC})
	assert.Error(t, err)
}

// The meta marks a swap whose output is buy-taxed, for the encoder.
func TestTaxedPool_MetaBuyTaxed(t *testing.T) {
	t.Parallel()
	sim := taxPool(t, mPendleTaxed)
	assert.True(t, sim.GetMetaInfo(taxPoolUSDC, taxPoolMPendle).(PoolMetaInfo).BuyTaxed)
	assert.False(t, sim.GetMetaInfo(taxPoolMPendle, taxPoolUSDC).(PoolMetaInfo).BuyTaxed)
}

// The meta marks a taxed input, so the encoder settles before swapping. A buy tax alone counts: the
// probe may have been unable to run the sell.
func TestTaxedPool_MetaInputTaxed(t *testing.T) {
	t.Parallel()
	for _, taxInfo := range []string{mPendleTaxed, `{"token":"` + taxPoolMPendle + `","buyTax":"100","pv":2}`} {
		sim := taxPool(t, taxInfo)
		assert.True(t, sim.GetMetaInfo(taxPoolMPendle, taxPoolUSDC).(PoolMetaInfo).InputTaxed)
		assert.False(t, sim.GetMetaInfo(taxPoolUSDC, taxPoolMPendle).(PoolMetaInfo).InputTaxed)
	}
	assert.False(t, taxPool(t, "").GetMetaInfo(taxPoolMPendle, taxPoolUSDC).(PoolMetaInfo).InputTaxed)
}
