package unipoolv3

import (
	"math"
	"slices"
	"strings"

	"github.com/holiman/uint256"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// gasModel is the gas a swapWithHint call adds to a route by the work the swap counts on the path the pair takes with
// the hint the route sends. It is fitted on swaps of the deployed pairs traced through a route contract, those with each
// input pulled just before its swap weighing four times those with every input pulled first, an over-estimate counted
// twice an under-estimate: where it misses, it reads slightly low.
type gasModel struct {
	base, logWalls, tickLiquidation, curveRead, spotRead, dynamicFee, collected, plan, boundary float64
	fill, freshFill, newtonStep, fastPoint, flip, newSlotFlip                                   float64

	// warmWall is what a later swap of the transaction adds for each wall it writes that an earlier swap wrote, up to
	// maxWarmWalls, and firstWarmWall what it adds once more when it writes any of them.
	warmWall, firstWarmWall float64
}

var (
	gasUnhinted = gasModel{base: 219_821, logWalls: 45_137, tickLiquidation: 42_358, curveRead: 26_622,
		spotRead: -14_332, dynamicFee: 2_863, collected: 994, plan: 17_004, boundary: 48_859, fill: 66_545,
		freshFill: 29_659, newtonStep: 2_568, fastPoint: 5_006, flip: 11_962, newSlotFlip: 9_976,
		warmWall: -81_970, firstWarmWall: 26_915}
	gasHinted = gasModel{base: 341_187, tickLiquidation: 47_754, curveRead: 18_237, spotRead: -3_454,
		dynamicFee: 6_083, collected: 3_662, boundary: 42_668, fill: 41_912, freshFill: -17_514, newtonStep: 2_373,
		fastPoint: 5_178, flip: 27_701, newSlotFlip: 23_199, warmWall: -21_858, firstWarmWall: -37_524}
)

// accrualGas is what the interest accrual adds to either model's gas, fitted with them: once when any side's interest
// accrued, each side whose interest accrued, and each side a liquidation plan projected from the accrued state.
var accrualGas = struct{ once, side, projection float64 }{once: -7_880, side: 20_171, projection: 35_951}

// feeGas is what the fee pots add, measured on the pair's frame: each protocol cut of the interest an accrual books,
// each of those cuts that writes its side's fee word from zero, and the FeeSync event the pair emits once when the
// swap marked the pots.
var feeGas = struct{ cut, newPot, sync float64 }{cut: 3_457, newPot: 17_100, sync: 6_118}

// laterGas is what a later swap of the transaction on the pair adds to its model's gas, besides the walls the earlier
// swaps left warm: base for the rest of the storage they left warm, and newWay when none of them swapped this way.
var laterGas = struct{ base, newWay float64 }{base: -166_212, newWay: 12_552}

// curveWriteGas is what either model adds for the curve words the swap rewrites, fitted with them: the price scale
// when the swap moves it, and each of the band's buy and sell prices it moves.
var curveWriteGas = struct{ priceScale, bandWord float64 }{priceScale: 7_469, bandWord: 2_314}

// maxWarmWalls is the most warm walls the traced later swaps wrote: the discount per warm wall stops there.
const maxWarmWalls = 20

// tokenSkew is, by token, what the pair's transfer of it out costs over its pull of it in with its two balance reads,
// on the transaction's first swap on the pair and on a later one; measured on the deployed pairs' tokens. A swap is
// charged half the skew of its OUT token less half that of its IN token: what both ways cost alike is in the models'
// base. A pair with a token not listed is charged no skew.
var tokenSkew = map[string][2]float64{
	"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48": {4_725, -3_775}, // USDC, Ethereum
	"0xdac17f958d2ee523a2206206994597c13d831ec7": {8_709, -2_091}, // USDT, Ethereum
	"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9": {894, -5_606},   // USD₮0, Arbitrum
	"0x82af49447d8a07e3bd95bd0d56f35241523fbab1": {1_228, -5_272}, // WETH, Arbitrum
	"0xe7e7e741c23a4767831a56a8c99f522c5ac1e7e7": {4_649, -2_651}, // EV, Arbitrum
}

// minHint is the fewest walls a hint saves gas for: below it, checking the hint costs more than the search it spares.
const minHint = 2

// executorGas is what the executor spends on a hop around the pair's call.
const executorGas = 15_674

// txSeen is what the route's earlier swaps on the pair did in the transaction, which the gas of its next swaps
// depends on.
type txSeen struct {
	swapped [2]bool    // the ways it swapped, by the OUT token's index
	walls   []sdk.Wall // the walls it wrote; appended to a copy, as clones share it
}

// add records the swap of info.
func (t *txSeen) add(info *SwapInfo) {
	t.swapped[info.out] = true
	t.walls = append(t.walls[:len(t.walls):len(t.walls)], info.walls...)
}

// swapGas is the hint to pass to the swap res of amountIn on st at now, 0 for none, and the hop's gas with it: the work
// of the path the pair takes with that hint. tokens are the pair's two tokens, out the OUT token's index and tx what the
// transaction did on the pair before.
func swapGas(st *sdk.State, tx *txSeen, tokens []string, out uint8, amountIn *uint256.Int, now uint64,
	res *sdk.SwapResult) (gas int64, kStar uint16) {
	m, w := &gasUnhinted, &res.Work
	if res.KStar >= minHint {
		// the hinted swap returns what the unhinted one returns (the tests check it on every recorded swap); a hint whose
		// path could not be run is not sent
		if h, err := sdk.SwapExactInHint(st, out == 0, amountIn, now, res.KStar); err == nil &&
			h.AmountOut.Eq(&res.AmountOut) {
			m, w, kStar = &gasHinted, &h.Work, res.KStar
		}
	}
	later := st.Tx.SpotCache.Key.Set
	g := m.base + m.logWalls*math.Log2(float64(res.KStar)+1) + m.tickLiquidation*float64(w.TickLiquidations) +
		m.curveRead*float64(w.CurveReads) + m.spotRead*float64(w.SpotReads) + m.dynamicFee*float64(w.DynamicFees) +
		m.collected*float64(w.Collected) + m.plan*float64(w.Plans) + m.boundary*float64(w.Boundaries) +
		m.fill*float64(w.Fills) + m.freshFill*float64(w.FreshFills) + m.newtonStep*float64(w.CurveSteps.Newton) +
		m.fastPoint*float64(w.CurveSteps.Fast) + m.flip*float64(w.Flips) + m.newSlotFlip*float64(w.NewSlotFlips) +
		accrualGas.side*float64(w.Accruals) + accrualGas.projection*float64(w.Projections) +
		feeGas.cut*float64(w.InterestCuts) + feeGas.newPot*float64(w.NewPotCuts)
	if w.Accruals > 0 {
		g += accrualGas.once
	}
	if w.FeeSyncs > 0 {
		g += feeGas.sync
	}
	pre, post := &st.Pair, &res.Post.Pair
	if !post.PriceScale.Eq(&pre.PriceScale) {
		g += curveWriteGas.priceScale
	}
	if !post.PriceBuy.Eq(&pre.PriceBuy) {
		g += curveWriteGas.bandWord
	}
	if !post.PriceSell.Eq(&pre.PriceSell) {
		g += curveWriteGas.bandWord
	}
	g += skew(tokens, out, later)
	if later {
		g += laterGas.base
		if !tx.swapped[out] {
			g += laterGas.newWay
		}
		var warm float64
		for _, wall := range w.Walls {
			if wall.Grid == out && slices.Contains(tx.walls, wall) {
				warm++
			}
		}
		if warm > 0 {
			g += m.firstWarmWall + m.warmWall*min(warm, maxWarmWalls)
		}
	}
	return executorGas + int64(g), kStar
}

// skew is half the token skew of the OUT token less half that of the IN token, on a first or a later swap.
func skew(tokens []string, out uint8, later bool) float64 {
	o, okOut := tokenSkew[strings.ToLower(tokens[out])]
	i, okIn := tokenSkew[strings.ToLower(tokens[1-out])]
	if !okOut || !okIn {
		return 0
	}
	k := 0
	if later {
		k = 1
	}
	return (o[k] - i[k]) / 2
}
