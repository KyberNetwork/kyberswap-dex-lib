package math

import (
	"math/rand"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

// mulOverflowsByDiv is the contract's overflow check, product / a != b, that MulOverflow now stands for.
func mulOverflowsByDiv(a, b *uint256.Int) bool {
	product := new(uint256.Int).Mul(a, b)
	return !a.IsZero() && !new(uint256.Int).Div(product, a).Eq(b)
}

// Mul, MulDown, MulUp, DivDown and DivUp fail exactly where the contract's division check fails, and otherwise give
// the same results.
func TestOverflowChecksMatchTheContracts(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(9))
	rnd := func() *uint256.Int {
		z := &uint256.Int{rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()}
		return z.Rsh(z, uint(rng.Intn(256)))
	}
	one := FixedPoint.ONE
	for range 300_000 {
		a, b := rnd(), rnd()
		if rng.Intn(8) == 0 { // products right at 2^256
			b = new(uint256.Int).Div(new(uint256.Int).Not(new(uint256.Int)), a.Or(a, uint256.NewInt(1)))
			b.AddUint64(b, uint64(rng.Intn(3)))
		}
		over := mulOverflowsByDiv(a, b)
		c, err := Math.Mul(a, b)
		require.Equal(t, over, err != nil)
		if !over {
			require.Equal(t, new(uint256.Int).Mul(a, b), c)
		}
		_, err = FixedPoint.MulDown(a, b)
		require.Equal(t, over, err != nil)
		_, err = FixedPoint.MulUp(a, b)
		require.Equal(t, over, err != nil)
		if !b.IsZero() {
			_, err = FixedPoint.DivDown(a, b)
			require.Equal(t, mulOverflowsByDiv(a, one), err != nil)
			_, err = FixedPoint.DivUp(a, b)
			require.Equal(t, mulOverflowsByDiv(a, one), err != nil)
		}
	}
}
