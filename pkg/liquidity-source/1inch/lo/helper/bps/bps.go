package bps

import "github.com/holiman/uint256"

// quo is val*scale/base rounded as big.Int.Div does (Euclidean), for a positive base.
func quo(val, scale int, base *uint256.Int) int64 {
	x, b := int64(val)*int64(scale), int64(base.Uint64())
	q := x / b
	if x%b < 0 {
		q--
	}
	return q
}

func FromFraction(val int, base *uint256.Int) uint16 {
	return uint16(quo(val, 10_000, base))
}

func FromPercent(val int, base *uint256.Int) uint16 {
	return uint16(quo(val, 100, base))
}

// ToFraction takes a non-negative val.
func ToFraction(val int, base *uint256.Int) *uint256.Int {
	tmp := uint256.NewInt(uint64(val))
	tmp.Mul(tmp, base)
	return tmp.Div(tmp, uint256.NewInt(10_000))
}

// ToPercent takes a non-negative val.
func ToPercent(val int, base *uint256.Int) *uint256.Int {
	tmp := uint256.NewInt(uint64(val))
	tmp.Mul(tmp, base)
	return tmp.Div(tmp, uint256.NewInt(100))
}
