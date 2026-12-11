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
