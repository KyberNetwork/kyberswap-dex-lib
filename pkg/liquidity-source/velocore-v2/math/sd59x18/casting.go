package sd59x18

import "github.com/holiman/uint256"

// SD wraps a copy of x, read as a two's-complement int256.
func SD(x *uint256.Int) *SD59x18 {
	return &SD59x18{value: *x}
}

// IntoInt256 returns a copy of the two's-complement value.
func IntoInt256(x *SD59x18) *uint256.Int {
	return x.value.Clone()
}
