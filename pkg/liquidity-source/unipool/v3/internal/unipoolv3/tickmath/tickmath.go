// Package tickmath ports the pair's tick grid math (TickMath and UniPoolPairTicks): price = e^(tick·lnBase).
package tickmath

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// Grid is the pair's packed TickGrid (UniPoolTypes, TickMath._buildGrid), unpacked, but the range size no swap reads.
type Grid struct {
	LnBase  uint64
	MinTick int32 // int24
	MaxTick int32 // int24
}

// maxPrice is TickMath.MAX_PRICE, the highest price of every grid.
var maxPrice = *uint256.MustFromDecimal("57815022151131386756303782211187007940748075867886491464141064982387492939866")

// PriceAtTick is e^(tick·lnBase) (WAD). Reverts TickMathInvalidTick outside [minTick, maxTick].
//
// port of TickMath._calcPriceAtTick.
func PriceAtTick(tick int32, g Grid) uint256.Int {
	if tick > g.MaxTick || tick < g.MinTick {
		revert.Throw(revert.ErrTickMathInvalidTick)
	}
	return expAt(tick, g.LnBase)
}

// TickAtPrice is the tick, rounded down, of a liquidation price on a loan side whose interest multiplier is
// interestMultiplier: the tick of price·M/RAY, maxTick above MAX_PRICE, minTick − 1 below the grid's lowest price.
//
// port of UniPoolPairTicks._calcTickAtPrice and TickMath._calcTickAtPrice.
func TickAtPrice(price, interestMultiplier *uint256.Int, g Grid) int32 {
	ceiling := fixedpoint.FullMulDiv(&maxPrice, fixedpoint.RAY, interestMultiplier)
	if price.Gt(&ceiling) {
		return g.MaxTick
	}
	unadjusted := fixedpoint.FullMulDiv(price, interestMultiplier, fixedpoint.RAY)
	// TickMath._minPrice: WAD / lnBase
	lnBase := uint256.NewInt(g.LnBase)
	var minPrice uint256.Int
	if unadjusted.Lt(minPrice.Div(fixedpoint.WAD, lnBase)) {
		return g.MinTick - 1
	}

	ln := fixedpoint.LnWad(&unadjusted)
	var tick int32
	if ln.Sign() >= 0 {
		estimate := fixedpoint.SDiv(&ln, lnBase)
		tick = g.MaxTick
		if maxTick := int256(g.MaxTick); !estimate.Sgt(&maxTick) {
			tick = int32(estimate.Uint64())
		}
	} else {
		// -int256(divUp(uint256(-ln), lnBase))
		ln = fixedpoint.Neg(&ln)
		estimate := fixedpoint.DivUp(&ln, lnBase)
		estimate = fixedpoint.Neg(&estimate)
		tick = g.MinTick
		if minTick := int256(g.MinTick); !estimate.Slt(&minTick) {
			tick = int32(estimate.Uint64())
		}
	}

	// the estimate can be one tick off either way
	if at := expAt(tick, g.LnBase); at.Gt(&unadjusted) {
		return max(tick-1, g.MinTick)
	}
	if tick < g.MaxTick {
		if next := expAt(tick+1, g.LnBase); !next.Gt(&unadjusted) {
			tick++
		}
	}
	return tick
}

// expAt is e^(tick·lnBase), unchecked against the grid's bounds.
//
// port of TickMath._expAt.
func expAt(tick int32, lnBase uint64) uint256.Int {
	t := int256(tick)
	x := fixedpoint.SMul(&t, uint256.NewInt(lnBase))
	return fixedpoint.ExpWad(&x)
}

// int256 is v as an int256 two's-complement word.
func int256(v int32) uint256.Int {
	var z uint256.Int
	z.SetUint64(uint64(v))
	if v < 0 {
		z[1], z[2], z[3] = ^uint64(0), ^uint64(0), ^uint64(0)
	}
	return z
}
