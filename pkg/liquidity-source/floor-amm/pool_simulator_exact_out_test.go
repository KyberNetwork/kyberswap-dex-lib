package flooramm

import (
	"math/big"
	"testing"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// CalcAmountIn on the golden books: dex-lib's own exact-out round trip both ways, then the least-input property (the
// input buys at least the amount, one less buys short of it) and purity (the book is unchanged after the search).
func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	seen, n := map[string]bool{}, 0
	for _, c := range loadBookCases(t) {
		if (c.Fn != "buy" && c.Fn != "sell") || c.StateIn == nil || seen[string(c.StateIn)] {
			continue
		}
		seen[string(c.StateIn)] = true
		s := poolOf(t, c.StateIn, 18)
		before := s.book
		t.Run(c.ID, func(t *testing.T) {
			testutil.TestCalcAmountIn(t, s, 8)
			for _, dir := range [][2]string{{"quote", "token"}, {"token", "quote"}} {
				for _, amt := range []int64{1_000_000_000_000, 1_000_000_000_000_000, 1_000_000_000_000_000_000} {
					want := big.NewInt(amt)
					r, err := s.CalcAmountIn(pool.CalcAmountInParams{TokenAmountOut: pool.TokenAmount{Token: dir[1], Amount: want}, TokenIn: dir[0]})
					if err != nil {
						continue
					}
					got := new(big.Int).Set(want)
					if r.RemainingTokenAmountOut != nil {
						got.Sub(got, r.RemainingTokenAmountOut.Amount)
					}
					out := func(in *big.Int) *big.Int {
						o, err := s.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: dir[0], Amount: in}, TokenOut: dir[1]})
						if err != nil {
							return new(big.Int)
						}
						return o.TokenAmountOut.Amount
					}
					if out(r.TokenAmountIn.Amount).Cmp(got) < 0 {
						t.Fatalf("%s→%s %d: input %s buys short", dir[0], dir[1], amt, r.TokenAmountIn.Amount)
					}
					if less := new(big.Int).Sub(r.TokenAmountIn.Amount, big.NewInt(1)); less.Sign() > 0 && out(less).Cmp(got) >= 0 {
						t.Fatalf("%s→%s %d: input %s is not the least", dir[0], dir[1], amt, r.TokenAmountIn.Amount)
					}
				}
			}
		})
		if s.book != before {
			t.Fatalf("%s: CalcAmountIn moved the book", c.ID)
		}
		if n++; n == 12 {
			break
		}
	}
	if n == 0 {
		t.Fatal("no golden book to search")
	}
}

func TestPoolSimulator_CalcAmountInRefusesStaleAndZero(t *testing.T) {
	c := loadBookCases(t)
	for _, k := range c {
		if k.StateIn == nil {
			continue
		}
		s := poolOf(t, k.StateIn, 18)
		if _, err := s.CalcAmountIn(pool.CalcAmountInParams{TokenAmountOut: pool.TokenAmount{Token: "token", Amount: big.NewInt(0)}, TokenIn: "quote"}); err != ErrZeroOut {
			t.Fatalf("zero: %v", err)
		}
		s.stale = true
		if _, err := s.CalcAmountIn(pool.CalcAmountInParams{TokenAmountOut: pool.TokenAmount{Token: "token", Amount: big.NewInt(1)}, TokenIn: "quote"}); err != ErrStaleAfterSwap {
			t.Fatalf("stale: %v", err)
		}
		return
	}
}
