package tickmath

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// Grid is UniPoolTypes.TickGrid, the packed uint128 the pair stores, unpacked: bits 0-63
// lnBase, 64-87 minTick and 88-111 maxTick (both sign-extended from 24 bits), 112-127 rangeSize (TickMath._lnBase
// _minTick, _maxTick, _rangeSize). Its fields are unipoolv3.TickGrid's, in the same order, so
// one converts to the other.
type Grid struct {
	LnBase    uint64
	MinTick   int32 // int24
	MaxTick   int32 // int24
	RangeSize uint16
}

// MaxPrice is TickMath.MAX_PRICE, the highest price of every grid.
var MaxPrice = *uint256.MustFromDecimal("57815022151131386756303782211187007940748075867886491464141064982387492939866")

// priceDivisor is TickMath.PRICE_DIVISOR, WAD.
var priceDivisor = *uint256.NewInt(1_000_000_000_000_000_000)

// The int24 range Solidity checks an int24 operation against (Panic(0x11) outside it).
const (
	int24Min = -1 << 23
	int24Max = 1<<23 - 1
)

// Unpack is the grid a packed TickGrid word holds, read as TickMath's getters read it: lnBase `and(grid,
// 0xffffffffffffffff)`, minTick `signextend(2, shr(64, grid))`, maxTick `signextend(2, shr(88, grid))`, rangeSize the low 16 bits of `shr(112, grid)` (a uint16 return).
func Unpack(word *uint256.Int) Grid {
	var w uint256.Int
	g := Grid{LnBase: word[0]}
	w.Rsh(word, 64)
	g.MinTick = signExtend24(w[0])
	w.Rsh(word, 88)
	g.MaxTick = signExtend24(w[0])
	w.Rsh(word, 112)
	g.RangeSize = uint16(w[0])
	return g
}

// signExtend24 is the int24 of a word's low 24 bits (the EVM's signextend(2, ·), or Solidity's cleanup of an int24).
func signExtend24(v uint64) int32 {
	return int32(int64(v<<40) >> 40)
}

// MinTick is the grid's lowest tick.
//
// port of TickMath._minTick: bits 64-87 sign-extended, which Grid holds unpacked.
func MinTick(g Grid) int32 {
	return g.MinTick
}

// MaxTick is the grid's highest tick.
//
// port of TickMath._maxTick: bits 88-111 sign-extended, which Grid holds unpacked.
func MaxTick(g Grid) int32 {
	return g.MaxTick
}

// MinPrice is the grid's lowest price, PRICE_DIVISOR / lnBase (0 for lnBase 0: the assembly's div).
//
// port of TickMath._minPrice.
func MinPrice(g Grid) uint256.Int {
	var p uint256.Int
	// div(1000000000000000000, and(grid, 0xffffffffffffffff)): the EVM's div, 0 on a zero divisor
	if g.LnBase != 0 {
		var ln uint256.Int
		ln.SetUint64(g.LnBase)
		p.Div(&priceDivisor, &ln)
	}
	return p
}

// PriceAtTick is e^(tick·lnBase) (WAD). Reverts TickMathInvalidTick outside [minTick, maxTick].
//
// port of TickMath._calcPriceAtTick.
func PriceAtTick(tick int32, g Grid) uint256.Int {
	// outside := or(sgt(tick, maxTick), slt(tick, minTick)); lnBase := and(grid, 0xffffffffffffffff)
	outside := tick > g.MaxTick || tick < g.MinTick
	var lnBase uint256.Int
	lnBase.SetUint64(g.LnBase)
	if outside {
		revert.Throw(revert.ErrTickMathInvalidTick)
	}
	// price_ = uint256(FixedPointMathLib.expWad(tick * lnBase)): the int24 widened to int256, a checked product
	t := int256(int64(tick))
	x := fixedpoint.SMul(&t, &lnBase)
	return fixedpoint.ExpWad(&x)
}

// TickAtPrice is the tick of a price, ln(price)/lnBase rounded up when roundUp (TickMath.Rounding.Up) and down
// otherwise (Rounding.Down), within [minTick, maxTick]. Reverts TickMathInvalidPrice outside [minPrice, MAX_PRICE].
//
// port of TickMath._calcTickAtPrice.
func TickAtPrice(price *uint256.Int, roundUp bool, g Grid) int32 {
	var lnBase uint256.Int
	lnBase.SetUint64(g.LnBase)
	minTick, maxTick := g.MinTick, g.MaxTick
	minPrice := MinPrice(g)
	if price.Lt(&minPrice) || price.Gt(&MaxPrice) {
		revert.Throw(revert.ErrTickMathInvalidPrice)
	}

	// int256 ln = FixedPointMathLib.lnWad(int256(price)): price <= MAX_PRICE < 2^255, the same word
	ln := fixedpoint.LnWad(price)

	var tick int32
	if ln.Sign() >= 0 {
		// int256 estimate = ln / lnBase (checked, truncating toward zero)
		estimate := fixedpoint.SDiv(&ln, &lnBase)
		// tick_ = estimate > maxTick ? maxTick : int24(estimate)
		maxW := int256(int64(maxTick))
		if estimate.Sgt(&maxW) {
			tick = maxTick
		} else {
			tick = signExtend24(estimate[0])
		}
	} else {
		// int256 estimate = -int256(FixedPointMathLib.divUp(uint256(-ln), uint256(lnBase)))
		negLn := fixedpoint.Neg(&ln)
		q := fixedpoint.DivUp(&negLn, &lnBase)
		estimate := fixedpoint.Neg(&q)
		// tick_ = estimate < minTick ? minTick : int24(estimate)
		minW := int256(int64(minTick))
		if estimate.Slt(&minW) {
			tick = minTick
		} else {
			tick = signExtend24(estimate[0])
		}
	}

	priceAtTick := expAtTick(tick, &lnBase)
	if priceAtTick.Gt(price) {
		if tick > minTick {
			tick = subInt24(tick, 1)
			if !roundUp {
				return tick
			}
			priceAtTick = expAtTick(tick, &lnBase)
			if priceAtTick.Lt(price) {
				tick = addInt24(tick, 1)
			}
		}
		return tick
	}

	if tick == maxTick {
		return tick
	}
	nextPrice := expAtTick(addInt24(tick, 1), &lnBase)
	if !nextPrice.Gt(price) {
		tick = addInt24(tick, 1)
		if tick == maxTick {
			return tick
		}
		priceAtTick = nextPrice
	}

	if roundUp && priceAtTick.Lt(price) {
		tick = addInt24(tick, 1)
	}
	return tick
}

// expAtTick is expAt on an int24 tick widened to int256.
func expAtTick(tick int32, lnBase *uint256.Int) uint256.Int {
	t := int256(int64(tick))
	return expAt(&t, lnBase)
}

// expAt is e^(tick·lnBase), unchecked against the grid's bounds; tick and lnBase are int256 words.
//
// port of TickMath._expAt.
func expAt(tick, lnBase *uint256.Int) uint256.Int {
	x := fixedpoint.SMul(tick, lnBase)
	return fixedpoint.ExpWad(&x)
}

// int256 is v as an int256 two's-complement word.
func int256(v int64) uint256.Int {
	var z uint256.Int
	z.SetUint64(uint64(v))
	if v < 0 {
		z[1], z[2], z[3] = ^uint64(0), ^uint64(0), ^uint64(0)
	}
	return z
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
