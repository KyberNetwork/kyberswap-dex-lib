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
	minPrice.Div(fixedpoint.WAD, lnBase)
	if unadjusted.Lt(&minPrice) {
		// TickMath._minTick(grid) - 1, a checked int24 subtraction
		return subInt24(g.MinTick, 1)
	}

	// TickMath._calcTickAtPrice(unadjustedPrice, Rounding.Down, grid) from here
	if unadjusted.Lt(&minPrice) || unadjusted.Gt(&maxPrice) {
		revert.Throw(revert.ErrTickMathInvalidPrice)
	}
	ln := fixedpoint.LnWad(&unadjusted)
	var tick int32
	if ln.Sign() >= 0 {
		estimate := fixedpoint.SDiv(&ln, lnBase)
		// tick_ = estimate > maxTick ? maxTick : int24(estimate)
		tick = g.MaxTick
		if maxTick := int256(g.MaxTick); !estimate.Sgt(&maxTick) {
			tick = signExtend24(estimate[0])
		}
	} else {
		// -int256(divUp(uint256(-ln), lnBase))
		ln = fixedpoint.Neg(&ln)
		estimate := fixedpoint.DivUp(&ln, lnBase)
		estimate = fixedpoint.Neg(&estimate)
		// tick_ = estimate < minTick ? minTick : int24(estimate)
		tick = g.MinTick
		if minTick := int256(g.MinTick); !estimate.Slt(&minTick) {
			tick = signExtend24(estimate[0])
		}
	}

	// the estimate can be one tick off either way
	if at := expAt(tick, g.LnBase); at.Gt(&unadjusted) {
		if tick > g.MinTick {
			tick = subInt24(tick, 1)
		}
		return tick
	}
	// the highest tick is never stepped past
	if tick == g.MaxTick {
		return tick
	}
	if next := expAt(addInt24(tick, 1), g.LnBase); !next.Gt(&unadjusted) {
		tick = addInt24(tick, 1)
	}
	return tick
}

// The int24 range Solidity checks an int24 operation against (Panic(0x11) outside it).
const (
	int24Min = -1 << 23
	int24Max = 1<<23 - 1
)

// signExtend24 is the int24 of a word's low 24 bits (Solidity's int24(·) of an int256).
func signExtend24(v uint64) int32 {
	return int32(int64(v<<40) >> 40)
}

// addInt24 is Solidity's checked int24 `a + b`: Panic(0x11) outside the int24 range.
func addInt24(a, b int32) int32 {
	r := int64(a) + int64(b)
	if r < int24Min || r > int24Max {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	return int32(r)
}

// subInt24 is Solidity's checked int24 `a - b`: Panic(0x11) outside the int24 range.
func subInt24(a, b int32) int32 {
	r := int64(a) - int64(b)
	if r < int24Min || r > int24Max {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	return int32(r)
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
