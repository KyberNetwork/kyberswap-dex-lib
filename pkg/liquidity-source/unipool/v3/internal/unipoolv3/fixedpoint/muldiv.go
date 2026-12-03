package fixedpoint

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// FullMulDiv is floor(x·y/d) on the 512-bit product.
//
// port of FixedPointMathLib.fullMulDiv: reverts FullMulDivFailed when d == 0 or the
// quotient does not fit 256 bits (the assembly's `d > p1` test, which is exactly "the quotient fits").
func FullMulDiv(x, y, d *uint256.Int) (z uint256.Int) {
	if d.IsZero() {
		revert.Throw(revert.ErrFullMulDivFailed)
	}
	// the product fits a word: the plain division (the assembly's `z := div(z, d)` branch)
	if _, overflow := z.MulOverflow(x, y); !overflow {
		z.Div(&z, d)
		return z
	}
	if _, overflow := z.MulDivOverflow(x, y, d); overflow {
		revert.Throw(revert.ErrFullMulDivFailed)
	}
	return z
}

// FullMulDivUp is ceil(x·y/d) on the 512-bit product.
//
// port of FixedPointMathLib.fullMulDivUp: fullMulDiv, then +1 when mulmod(x, y, d) is
// nonzero, FullMulDivFailed if that increment wraps.
func FullMulDivUp(x, y, d *uint256.Int) (z uint256.Int) {
	if d.IsZero() {
		revert.Throw(revert.ErrFullMulDivFailed)
	}
	var lo uint256.Int
	if _, overflow := lo.MulOverflow(x, y); !overflow {
		var r uint256.Int
		z.DivMod(&lo, d, &r)
		if !r.IsZero() {
			z.AddUint64(&z, 1)
			if z.IsZero() {
				revert.Throw(revert.ErrFullMulDivFailed)
			}
		}
		return z
	}
	if _, overflow := z.MulDivOverflow(x, y, d); overflow {
		revert.Throw(revert.ErrFullMulDivFailed)
	}
	// the remainder x·y − q·d is below d < 2^256, so it equals its own low word: (x·y mod 2^256) − (q·d mod 2^256)
	var qd uint256.Int
	qd.Mul(&z, d)
	if !lo.Eq(&qd) {
		z.AddUint64(&z, 1)
		if z.IsZero() {
			revert.Throw(revert.ErrFullMulDivFailed)
		}
	}
	return z
}

// fullMulDivUnchecked is FixedPointMathLib.fullMulDivUnchecked: the 512-bit quotient
// modulo 2^256, with no check. Its callers (sqrtWad, cbrtWad) pass a nonzero d and a quotient that fits.
func fullMulDivUnchecked(x, y, d *uint256.Int) (z uint256.Int) {
	z.MulDivOverflow(x, y, d)
	return z
}

// MulDiv is floor(x·y/d) on a 256-bit product.
//
// port of FixedPointMathLib.mulDiv: MulDivFailed when x·y overflows or d == 0.
func MulDiv(x, y, d *uint256.Int) (z uint256.Int) {
	if _, overflow := z.MulOverflow(x, y); overflow || d.IsZero() {
		revert.Throw(revert.ErrMulDivFailed)
	}
	z.Div(&z, d)
	return z
}

// MulDivUp is ceil(x·y/d) on a 256-bit product.
//
// port of FixedPointMathLib.mulDivUp: MulDivFailed when x·y overflows or d == 0.
func MulDivUp(x, y, d *uint256.Int) (z uint256.Int) {
	var p uint256.Int
	if _, overflow := p.MulOverflow(x, y); overflow || d.IsZero() {
		revert.Throw(revert.ErrMulDivFailed)
	}
	var r uint256.Int
	z.DivMod(&p, d, &r)
	if !r.IsZero() {
		z.AddUint64(&z, 1)
	}
	return z
}

// DivUp is ceil(x/d).
//
// port of FixedPointMathLib.divUp: DivFailed when d == 0.
func DivUp(x, d *uint256.Int) (z uint256.Int) {
	if d.IsZero() {
		revert.Throw(revert.ErrDivFailed)
	}
	var r uint256.Int
	z.DivMod(x, d, &r)
	if !r.IsZero() {
		z.AddUint64(&z, 1)
	}
	return z
}

// MathFullMulDiv is MathUtils.fullMulDiv(uint128 x, uint256 y, uint256 d): fullMulDiv on a
// uint128 first operand. The caller holds x below 2^128 (a uint128 storage field).
func MathFullMulDiv(x, y, d *uint256.Int) uint256.Int {
	return FullMulDiv(x, y, d)
}

// MulDivChecked is MathUtils.mulDivChecked: mulDiv, then SafeCastLib.toUint128 of the result.
func MulDivChecked(x, y, d *uint256.Int) uint256.Int {
	z := MulDiv(x, y, d)
	return ToUint128(&z)
}

// MulDivUnchecked is MathUtils.mulDivUnchecked: mulDiv, then the result truncated to its low
// 128 bits (`uint128(...)`, no check).
func MulDivUnchecked(x, y, d *uint256.Int) uint256.Int {
	z := MulDiv(x, y, d)
	z[2], z[3] = 0, 0
	return z
}

// RawSub128 is MathUtils.rawSub: the uint128 `x - y` in an unchecked block, wrapping modulo
// 2^128.
func RawSub128(x, y *uint256.Int) (z uint256.Int) {
	z.Sub(x, y)
	z[2], z[3] = 0, 0
	return z
}
