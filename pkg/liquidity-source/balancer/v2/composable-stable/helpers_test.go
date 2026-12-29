package composablestable

import (
	"math/big"

	"github.com/holiman/uint256"
)

func u256s(in ...*big.Int) []uint256.Int {
	out := make([]uint256.Int, len(in))
	for i, v := range in {
		out[i] = *uint256.MustFromBig(v)
	}
	return out
}
