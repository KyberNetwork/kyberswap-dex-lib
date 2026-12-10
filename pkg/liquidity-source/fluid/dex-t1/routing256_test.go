package dexT1

import (
	"math/big"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/require"
)

// swapRoutingIn256 must equal the big.Int version for every input it accepts, including the negative results.
func TestSwapRoutingIn256MatchesBig(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	pick := func() *big.Int { return new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(1+rng.Intn(100)))) }
	var fast, neg int
	for range 200000 {
		tt, x, y, x2, y2 := pick(), pick(), pick(), pick(), pick()
		if x.Sign() == 0 || y.Sign() == 0 || x2.Sign() == 0 || y2.Sign() == 0 {
			continue
		}
		want := swapRoutingInBig(tt, x, y, x2, y2)
		if got, ok := swapRoutingIn256(tt, x, y, x2, y2); ok {
			fast++
			if want.Sign() < 0 {
				neg++
			}
			require.Zero(t, want.Cmp(got), "%v %v %v %v %v: want %v got %v", tt, x, y, x2, y2, want, got)
		}
	}
	require.Greater(t, fast, 50000)
	require.Greater(t, neg, 1000)
}
