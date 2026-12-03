package fixedpoint

import (
	"github.com/holiman/uint256"
)

// ZeroFloorSub is max(0, x − y).
//
// port of FixedPointMathLib.zeroFloorSub.
func ZeroFloorSub(x, y *uint256.Int) (z uint256.Int) {
	if x.Gt(y) {
		z.Sub(x, y)
	}
	return z
}

// SaturatingSub is max(0, x − y).
//
// port of FixedPointMathLib.saturatingSub.
func SaturatingSub(x, y *uint256.Int) uint256.Int {
	return ZeroFloorSub(x, y)
}

// SaturatingAdd is min(2^256 − 1, x + y).
//
// port of FixedPointMathLib.saturatingAdd.
func SaturatingAdd(x, y *uint256.Int) (z uint256.Int) {
	if _, overflow := z.AddOverflow(x, y); overflow {
		z.SetAllOne()
	}
	return z
}

// SaturatingMul is min(2^256 − 1, x · y).
//
// port of FixedPointMathLib.saturatingMul.
func SaturatingMul(x, y *uint256.Int) (z uint256.Int) {
	if _, overflow := z.MulOverflow(x, y); overflow {
		z.SetAllOne()
	}
	return z
}

// Min is the smaller of x and y.
//
// port of FixedPointMathLib.min(uint256,uint256).
func Min(x, y *uint256.Int) uint256.Int {
	if y.Lt(x) {
		return *y
	}
	return *x
}

// Max is the larger of x and y.
//
// port of FixedPointMathLib.max(uint256,uint256).
func Max(x, y *uint256.Int) uint256.Int {
	if y.Gt(x) {
		return *y
	}
	return *x
}

// Dist is |x − y|.
//
// port of FixedPointMathLib.dist(uint256,uint256).
func Dist(x, y *uint256.Int) (z uint256.Int) {
	if x.Gt(y) {
		z.Sub(x, y)
	} else {
		z.Sub(y, x)
	}
	return z
}

// SMin is the smaller of the int256 words x and y.
//
// port of FixedPointMathLib.min(int256,int256).
func SMin(x, y *uint256.Int) uint256.Int {
	if y.Slt(x) {
		return *y
	}
	return *x
}

// SMax is the larger of the int256 words x and y.
//
// port of FixedPointMathLib.max(int256,int256).
func SMax(x, y *uint256.Int) uint256.Int {
	if y.Sgt(x) {
		return *y
	}
	return *x
}

// SDist is |x − y| of two int256 words, as a uint256 (the assembly's wrapping `sub(y, x)` with its sign flip).
//
// port of FixedPointMathLib.dist(int256,int256).
func SDist(x, y *uint256.Int) (z uint256.Int) {
	if x.Sgt(y) {
		z.Sub(x, y)
	} else {
		z.Sub(y, x)
	}
	return z
}

// Log2 is the index of x's most significant bit, 0 for x == 0.
//
// port of FixedPointMathLib.log2: the assembly's de Bruijn lookup computes exactly the
// MSB index, which is the bit length less one.
func Log2(x *uint256.Int) uint64 {
	if x.IsZero() {
		return 0
	}
	return uint64(x.BitLen() - 1)
}
