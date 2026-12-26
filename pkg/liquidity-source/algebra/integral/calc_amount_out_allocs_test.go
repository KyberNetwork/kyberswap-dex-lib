package integral

import (
	"math/big"
	"math/rand"
	"testing"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// TestCalcAmountOutAllocs pins CalcAmountOut's heap allocations, summed over random pools both ways: the amount,
// the swap's state, its step and its price limit stay on the stack (a func value for the swap's steps or the
// token deltas, or a callback on the loop, moved them to the heap). Fewer is fine: lower the bound.
func TestCalcAmountOutAllocs(t *testing.T) {
	const maxAllocs = 158
	rng := rand.New(rand.NewSource(7))
	amount := new(big.Int).Lsh(big.NewInt(1), 80)
	var total float64
	for i := 0; i < 40; i++ {
		p := randomAmtOutQuoterPool(t, rng)
		for _, in := range []string{"a", "b"} {
			param := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: in, Amount: amount},
				TokenOut: map[string]string{"a": "b", "b": "a"}[in]}
			total += testutil.Allocs(20, func() { _, _ = p.CalcAmountOut(param) })
		}
	}
	if total > maxAllocs {
		t.Fatalf("CalcAmountOut allocations %.0f, at most %d", total, maxAllocs)
	}
}
