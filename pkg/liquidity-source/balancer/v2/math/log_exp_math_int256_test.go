package math

import (
	"math/rand"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

// powRef is Pow with its math on big.Int (powBig).
func powRef(x, y *uint256.Int) (*uint256.Int, error) {
	l := LogExpMath
	if y.IsZero() || x.IsZero() || !new(uint256.Int).Rsh(x, 255).IsZero() || y.Cmp(l.MILD_EXPONENT_BOUND) >= 0 {
		return l.Pow(x, y) // the bounds checks before the math are shared
	}
	return l.powBig(x, y)
}

// Pow on int256 is Pow on big.Int, result and error, across its whole domain: random bases and exponents at every
// size, the ln36 window around 1, the exponent bounds and powers of two around them.
func TestPowMatchesBig(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(5))
	randBits := func(bits int) *uint256.Int {
		z := &uint256.Int{rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()}
		if bits < 256 {
			z.And(z, new(uint256.Int).SubUint64(new(uint256.Int).Lsh(uint256.NewInt(1), uint(bits)), 1))
		}
		return z
	}
	one := uint256.NewInt(1e18)
	var xs, ys []*uint256.Int
	for range 3000 {
		xs = append(xs, randBits(1+rng.Intn(256)))
		ys = append(ys, randBits(1+rng.Intn(200)))
	}
	for range 3000 { // near 1: the ln36 window and its edges
		d := randBits(1 + rng.Intn(60))
		xs = append(xs, new(uint256.Int).Add(one, d), new(uint256.Int).Sub(one, new(uint256.Int).Mod(d, one)))
		ys = append(ys, randBits(1+rng.Intn(70)), randBits(1+rng.Intn(70)))
	}
	for _, e := range []*uint256.Int{LogExpMath.MILD_EXPONENT_BOUND, uint256.NewInt(1e18), uint256.NewInt(4e18)} {
		for d := uint64(0); d < 3; d++ {
			ys = append(ys, new(uint256.Int).SubUint64(e, d), new(uint256.Int).AddUint64(e, d))
		}
	}
	for b := uint(0); b < 256; b++ {
		p := new(uint256.Int).Lsh(uint256.NewInt(1), b)
		xs = append(xs, p, new(uint256.Int).AddUint64(p, 1), new(uint256.Int).SubUint64(p, 1))
	}
	for _, x := range []string{"900000000000000000", "900000000000000001", "1100000000000000000", "1099999999999999999"} {
		xs = append(xs, uint256.MustFromDecimal(x))
	}
	n := 0
	for i := 0; i < 200_000; i++ {
		x, y := xs[rng.Intn(len(xs))], ys[rng.Intn(len(ys))]
		want, werr := powRef(x, y)
		got, gerr := LogExpMath.Pow(x, y)
		require.Equal(t, werr, gerr, "x %s y %s", x.Dec(), y.Dec())
		if werr == nil {
			require.Equal(t, want.Dec(), got.Dec(), "x %s y %s", x.Dec(), y.Dec())
			n++
		}
	}
	t.Logf("%d results compared", n)
	require.Greater(t, n, 10_000)
}
