//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tickmath"
)

// The lending ticks of UniPoolPairPriceEma: each loan side's borrower-favoring lending price and its tick, off one solve of the committed
// or projected reserves. The band, the spot and the solves they read are in price_ema.go. _lendingPrice
// serves the borrow and order doors and is reached by no swap: not ported. No `unchecked` block: every operator is
// checked.

// The int24 bounds, the sentinels of the loan grid: lowestTick is int24Max while a side has no loan
// (UniPoolPairState._hasLoans, UniPoolPairState), and a lending tick not priced is int24Min
// (UniPoolPairPriceEma._lendingTicks, UniPoolPairPriceEma).
const (
	int24Max int32 = 1<<23 - 1
	int24Min int32 = -1 << 23
)

// lendingPriceCore is the loan's lending price (WAD): the conservative pick of a band anchor against the live spot,
// its WAD reciprocal rounded up for a token0 loan (2^256 − 1 on a zero pick).
//
// port of UniPoolPairPriceEma._lendingPriceCore.
func lendingPriceCore(liveSpot, priceBuy, priceSell *uint256.Int, isToken0Borrowed, favorBorrower bool) uint256.Int {
	var spot uint256.Int
	if isToken0Borrowed != favorBorrower {
		spot = fp.Min(priceSell, liveSpot)
	} else {
		spot = fp.Max(priceBuy, liveSpot)
	}
	if isToken0Borrowed {
		if spot.IsZero() {
			return maxUint256
		}
		return fp.FullMulDivUp(fp.WAD, fp.WAD, &spot)
	}
	return spot
}

// bandOnlyLendingPrice is lendingPriceCore with the band edge the min/max would pick as its live spot: the price of
// reserves the curve cannot price.
//
// port of UniPoolPairPriceEma._bandOnlyLendingPrice.
func bandOnlyLendingPrice(priceBuy, priceSell *uint256.Int, isToken0Borrowed, favorBorrower bool) uint256.Int {
	bandEdge := priceBuy
	if isToken0Borrowed != favorBorrower {
		bandEdge = priceSell
	}
	return lendingPriceCore(bandEdge, priceBuy, priceSell, isToken0Borrowed, favorBorrower)
}

// cacheCommittedLendingTicks solves the committed reserves into the spot cache (a cache holding them is kept), then
// prices each requested side's lending tick off that solve. A zero multiplier skips its side.
//
// port of UniPoolPairPriceEma.cacheCommittedLendingTicks.
func (x *call) cacheCommittedLendingTicks(multiplier0, multiplier1 *uint256.Int) (status curve.Priceability, tick0,
	tick1 int32) {
	c := x.curveFromStorage()
	var liveSpotWad, liveSpot uint256.Int
	status, _, liveSpotWad = x.solveCommittedCached(&c)
	status, liveSpot = spotOf(status, &liveSpotWad, &c.PriceScale, true)
	tick0, tick1 = x.lendingTicksOf(status, &liveSpot, multiplier0, multiplier1)
	return status, tick0, tick1
}

// lendingTicks prices each requested side's lending tick at the given pricing reserves (committed or projected),
// off one raw solve served from the spot cache when it holds that state; it returns the solve, its Key set only
// when it ran cold. reserve0 and reserve1 are uint128.
//
// port of UniPoolPairPriceEma.lendingTicks.
func (x *call) lendingTicks(reserve0, reserve1, multiplier0, multiplier1 *uint256.Int) (status curve.Priceability,
	tick0, tick1 int32, solve curveSolve) {
	solve = x.projectedSolve(reserve0, reserve1)
	var liveSpot uint256.Int
	status, liveSpot = spotOf(solve.Status, &solve.LiveSpotWad, &x.s.Pair.PriceScale, true)
	tick0, tick1 = x.lendingTicksOf(status, &liveSpot, multiplier0, multiplier1)
	return status, tick0, tick1, solve
}

// lendingTicksOf is each requested side's lending tick off a solve's classification, at the band updateState leaves
// at this block: int24Min for a skipped side, both int24Min on OutOfRatio.
//
// port of UniPoolPairPriceEma._lendingTicks: renamed, lendingTicks being the public
// function's port.
func (x *call) lendingTicksOf(status curve.Priceability, liveSpot, multiplier0, multiplier1 *uint256.Int) (tick0,
	tick1 int32) {
	tick0, tick1 = int24Min, int24Min
	if status == curve.OutOfRatio {
		return tick0, tick1
	}
	priceBuy, priceSell, grid := x.previewBandAndGrid()
	if !multiplier0.IsZero() {
		tick0 = lendingTick(true, status, liveSpot, &priceBuy, &priceSell, multiplier0, grid)
	}
	if !multiplier1.IsZero() {
		tick1 = lendingTick(false, status, liveSpot, &priceBuy, &priceSell, multiplier1, grid)
	}
	return tick0, tick1
}

// lendingTick is one side's lending tick: the tick of its borrower-favoring lending price (the band alone unless
// Priced), net of its interest multiplier, rounded down.
//
// port of UniPoolPairPriceEma._lendingTick.
func lendingTick(isToken0 bool, status curve.Priceability, liveSpot, priceBuy, priceSell, multiplier *uint256.Int,
	grid TickGrid) int32 {
	var lendingPrice uint256.Int
	if status == curve.Priced {
		lendingPrice = lendingPriceCore(liveSpot, priceBuy, priceSell, isToken0, true)
	} else {
		lendingPrice = bandOnlyLendingPrice(priceBuy, priceSell, isToken0, true)
	}
	// Ticks._calcTickAtPrice(lendingPrice, multiplier, RAY, false, grid)
	return tickmath.TickAtPriceAdjusted(&lendingPrice, multiplier, fp.RAY, false, unitGrid(grid))
}
