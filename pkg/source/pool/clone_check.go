//go:build clonecheck

package pool

import (
	"fmt"
	"math/big"
	"reflect"
	"sync"

	clone "github.com/huandu/go-clone/generic"
)

// The overlay in scripts/clonecheck.py calls CheckClone after a fixture quotes
// successfully. Bound the work per concrete simulator and prevent recursion
// when the property itself quotes the same simulator.
var checked sync.Map

func CheckClone(orig IPoolSimulator, p CalcAmountOutParams, first *CalcAmountOutResult) {
	if first == nil || !first.IsValid() {
		return
	}
	typ := reflect.TypeOf(orig)
	if _, seen := checked.LoadOrStore(typ, true); seen {
		return
	}
	VerifyClone(orig, p, first)
	fmt.Printf("clonecheck passed %s\n", typ.Elem().PkgPath())
}

// Match the router's fallback for simulators without a custom clone.
func copySimulator(s IPoolSimulator) IPoolSimulator {
	c := s.CloneState()
	if c == nil || reflect.ValueOf(c).IsNil() {
		return clone.Slowly(s)
	}
	return c
}

func VerifyClone(orig IPoolSimulator, p CalcAmountOutParams, first *CalcAmountOutResult) {
	// Snapshot values before a shared integer could be mutated by UpdateBalance.
	snapshot := func(r *CalcAmountOutResult) string {
		return fmt.Sprintf("%s %s fee=%v remaining=%v gas=%d", r.TokenAmountOut.Token, r.TokenAmountOut.Amount, r.Fee, r.RemainingTokenAmountIn, r.Gas)
	}
	before := snapshot(first)
	quote := func(s IPoolSimulator, update bool) {
		q := p
		q.TokenAmountIn.Amount = new(big.Int).Set(p.TokenAmountIn.Amount)
		if p.Limit != nil {
			q.Limit = p.Limit.Clone()
			if q.Limit == nil || reflect.ValueOf(q.Limit).IsNil() {
				q.Limit = clone.Slowly(p.Limit)
			}
		}
		r, err := s.CalcAmountOut(q)
		if err != nil || r == nil || !r.IsValid() || snapshot(r) != before {
			panic(fmt.Sprintf("%T: quote changed after cloning, want %s, got %+v (%v)", s, before, r, err))
		}
		if update {
			u := UpdateBalanceParams{TokenAmountIn: q.TokenAmountIn, TokenAmountOut: *r.TokenAmountOut, SwapInfo: r.SwapInfo, SwapLimit: q.Limit}
			if r.Fee != nil {
				u.Fee = *r.Fee
			}
			if rem := r.RemainingTokenAmountIn; rem != nil {
				u.TokenAmountIn.Amount.Sub(u.TokenAmountIn.Amount, rem.Amount)
			}
			s.UpdateBalance(u)
		}
	}
	// A read-only fixture races against independent writers. A second phase
	// updates a disposable parent and its children to catch stale back-pointers.
	for _, parent := range []IPoolSimulator{orig, copySimulator(orig)} {
		if parent == nil {
			panic(fmt.Sprintf("%T: nil CloneState", orig))
		}
		left, right := copySimulator(parent), copySimulator(parent)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i, s := range []IPoolSimulator{left, right, parent} {
			wg.Go(func() { <-start; quote(s, i < 2 || parent != orig) })
		}
		close(start)
		wg.Wait()
		quote(orig, false)
	}
}
