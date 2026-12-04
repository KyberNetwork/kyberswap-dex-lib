package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tickmath"
)

// UniPoolPairPriceEma's lending ticks: the tick each loan side is liquidated from.

// lendingPrice is a loan's borrower-favoring lending price (WAD): the better of a band anchor and the live spot (the
// anchor alone when the curve cannot price the reserves), its WAD reciprocal rounded up for a token0 loan (2^256 − 1 on a
// zero pick).
//
// port of UniPoolPairPriceEma._lendingPriceCore and _bandOnlyLendingPrice.
func (x *call) lendingPrice(liveSpot *uint256.Int, priced, isToken0Borrowed bool) uint256.Int {
	p := &x.s.Pair
	if !isToken0Borrowed {
		if !priced {
			return p.PriceSell
		}
		return fp.Min(&p.PriceSell, liveSpot)
	}
	spot := p.PriceBuy
	if priced {
		spot = fp.Max(&spot, liveSpot)
	}
	if spot.IsZero() {
		return fp.MaxUint256
	}
	return fp.FullMulDivUp(fp.WAD, fp.WAD, &spot)
}

// cacheCommittedLendingTicks solves the committed reserves into the spot cache (a cache holding them is kept), then
// prices the lending tick of each side with loans off that solve.
//
// port of UniPoolPairPriceEma.cacheCommittedLendingTicks.
func (x *call) cacheCommittedLendingTicks() (status curve.Priceability, tick0, tick1 int32) {
	c := x.curveFromStorage()
	status, liveSpotWad := x.solveCommittedCached(&c)
	status, liveSpot := spotOf(status, &liveSpotWad, &c.PriceScale, true)
	tick0, tick1 = x.lendingTicksOf(status, &liveSpot)
	return status, tick0, tick1
}

// lendingTicks prices the lending tick of each side with loans at the given pricing reserves (committed or projected), off
// one raw solve served from the spot cache when it holds that state; it returns the solve, its Key set only when it ran
// cold.
//
// port of UniPoolPairPriceEma.lendingTicks.
func (x *call) lendingTicks(reserve0, reserve1 *uint256.Int) (status curve.Priceability, tick0, tick1 int32,
	solve curveSolve) {
	solve = x.projectedSolve(reserve0, reserve1)
	var liveSpot uint256.Int
	status, liveSpot = spotOf(solve.Status, &solve.LiveSpotWad, &x.s.Pair.PriceScale, true)
	tick0, tick1 = x.lendingTicksOf(status, &liveSpot)
	return status, tick0, tick1, solve
}

// lendingTicksOf is each side's lending tick off a solve's classification: int24.min for a side without loans, both
// int24.min on OutOfRatio.
//
// port of UniPoolPairPriceEma._lendingTicks.
func (x *call) lendingTicksOf(status curve.Priceability, liveSpot *uint256.Int) (tick0, tick1 int32) {
	tick0, tick1 = minInt24, minInt24
	if status == curve.OutOfRatio {
		return tick0, tick1
	}
	if x.hasLoans(0) {
		price := x.lendingPrice(liveSpot, status == curve.Priced, true)
		tick0 = tickmath.TickAtPrice(&price, &x.s.Token[0].InterestMultiplier, x.s.Pair.TickGrid)
	}
	if x.hasLoans(1) {
		price := x.lendingPrice(liveSpot, status == curve.Priced, false)
		tick1 = tickmath.TickAtPrice(&price, &x.s.Token[1].InterestMultiplier, x.s.Pair.TickGrid)
	}
	return tick0, tick1
}
