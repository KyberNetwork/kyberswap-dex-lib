package baseline

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The tests state their vectors in big.Int; these convert them to the native types.

var twoBI = big.NewInt(2)

func addBI(x, y *big.Int) *big.Int { return new(big.Int).Add(x, y) }
func subBI(x, y *big.Int) *big.Int { return new(big.Int).Sub(x, y) }
func mulBI(x, y *big.Int) *big.Int { return new(big.Int).Mul(x, y) }
func divBI(x, y *big.Int) *big.Int { return new(big.Int).Div(x, y) }

func uToBI(x *uint256.Int) *big.Int { return val(x).ToBig() }

func nonNilBI(x *big.Int) *big.Int {
	if x == nil {
		return new(big.Int)
	}
	return x
}

// s256 is the two's complement form of x.
func s256(x *big.Int) *uint256.Int {
	u := uint256.MustFromBig(new(big.Int).Abs(x))
	if x.Sign() < 0 {
		u.Neg(u)
	}
	return u
}

func signedBI(x *uint256.Int) *big.Int {
	if x.Sign() < 0 {
		return new(big.Int).Neg(new(uint256.Int).Neg(x).ToBig())
	}
	return x.ToBig()
}

func expWadBI(x *big.Int) (*big.Int, error) {
	r, err := expWad(s256(x))
	return signedBI(&r), err
}

func lnWadBI(x *big.Int) (*big.Int, error) {
	r, err := lnWad(s256(x))
	return signedBI(&r), err
}

func legacy(sim *PoolSimulator) testutil.LegacySim { return testutil.LegacySim{IPoolSim: sim} }
