package utils

import (
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"
)

type Rounding int

const (
	Ceil Rounding = iota
	Floor
)

// MulDiv returns a*b/x with the given rounding. A result above 2^256-1 saturates.
func MulDiv(a, b, x *uint256.Int, rounding Rounding) *uint256.Int {
	res := new(uint256.Int)
	if rounding == Ceil {
		if v3Utils.MulDivRoundingUpV2(a, b, x, res) != nil {
			res.SetAllOne()
		}
	} else if _, overflow := res.MulDivOverflow(a, b, x); overflow {
		res.SetAllOne()
	}
	return res
}
