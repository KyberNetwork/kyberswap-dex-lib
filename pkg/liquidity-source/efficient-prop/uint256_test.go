package efficientprop

import (
	"math/big"

	"github.com/holiman/uint256"
)

// The tracker's amounts and words are uint256; the chain mocks and the expected values are big.Int (go-ethereum's
// packer takes no other). These convert between the two, nil staying nil.
func u256(b *big.Int) *uint256.Int {
	if b == nil {
		return nil
	}
	return uint256.MustFromBig(b)
}

func u256s(bs []*big.Int) []*uint256.Int {
	if bs == nil {
		return nil
	}
	out := make([]*uint256.Int, len(bs))
	for i, b := range bs {
		out[i] = u256(b)
	}
	return out
}

func bigs(us []*uint256.Int) []*big.Int {
	if us == nil {
		return nil
	}
	out := make([]*big.Int, len(us))
	for i, u := range us {
		if u != nil {
			out[i] = u.ToBig()
		}
	}
	return out
}

func u256x2(a, b *big.Int) (*uint256.Int, *uint256.Int) { return u256(a), u256(b) }
