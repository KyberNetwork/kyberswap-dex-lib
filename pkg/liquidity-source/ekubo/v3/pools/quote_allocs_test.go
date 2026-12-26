package pools

import (
	"math/rand"
	"testing"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// TestQuoteAllocs pins the heap allocations of Quote and of the amount-out quoter, summed over random pools both
// ways at an amount that crosses their ticks: Quote's loop is inline, and a step's next tick stays on the stack
// (a pointer to it, returned from the step, cost one allocation per step). Fewer is fine: lower the bounds.
func TestQuoteAllocs(t *testing.T) {
	const maxQuote, maxQuoter = 4584, 517
	rng := rand.New(rand.NewSource(7))
	amount := new(uint256.Int).Lsh(uint256.NewInt(1), 100)
	var plain, quoted float64
	for i := 0; i < 40; i++ {
		cp, _ := randomAmtOutQuoterPool(rng)
		for _, isToken1 := range []bool{false, true} {
			plain += testutil.Allocs(20, func() { _, _ = cp.Quote(amount, isToken1) })
			q := NewConcentratedSwapCheckpoints(cp, isToken1)
			_, _ = q.Quote(amount) // the walk
			quoted += testutil.Allocs(20, func() { _, _ = q.Quote(amount) })
		}
	}
	if plain > maxQuote || quoted > maxQuoter {
		t.Fatalf("allocations: Quote %.0f (at most %d), quoter %.0f (at most %d)", plain, maxQuote, quoted, maxQuoter)
	}
}
