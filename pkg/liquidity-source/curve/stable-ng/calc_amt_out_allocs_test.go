package stableng

import (
	"testing"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// TestCalcAmtOutAllocs pins CalcAmtOut's heap allocations on the d-cache test pools, every pair both ways, to its
// result's three: GetDy is called directly, so the amounts stay on the stack (a closure for it moved them to the
// heap).
func TestCalcAmtOutAllocs(t *testing.T) {
	n := 0
	for _, js := range dCacheTestPools {
		s := newDCacheTestPool(t, js, nil)
		for i, in := range s.Info.Tokens {
			for j, out := range s.Info.Tokens {
				if i == j {
					continue
				}
				amount := new(uint256.Int).Div(&s.Reserves[i], uint256.NewInt(1000))
				param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: *amount}, TokenOut: out}
				if _, err := s.CalcAmtOut(param); err != nil {
					continue
				}
				if allocs := testutil.Allocs(20, func() { _, _ = s.CalcAmtOut(param) }); allocs > 3 {
					t.Fatalf("%s %d -> %d: CalcAmtOut allocations %.0f, at most 3", s.Info.Address, i, j, allocs)
				}
				n++
			}
		}
	}
	if n == 0 {
		t.Fatal("no quotes")
	}
}
