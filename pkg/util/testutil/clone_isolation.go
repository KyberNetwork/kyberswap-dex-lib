package testutil

import (
	"fmt"
	"math/big"
	"reflect"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"
	goclone "github.com/huandu/go-clone/generic"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// CloneSwap is one swap a clone check applies: CalcAmountOut of AmountIn of TokenIn for TokenOut, then UpdateBalance
// with that result.
type CloneSwap struct {
	TokenIn, TokenOut string
	AmountIn          *big.Int
}

// cloneSweep scales each swap's amount for the equivalence sweep (per mille).
var cloneSweep = []int64{1, 10, 100, 500, 1000, 2000, 5000}

// TestCloneIsolation fails t unless CheckCloneIsolation passes, then runs concurrent quotes on sim while other
// goroutines clone it and swap on their clones (meaningful under -race).
func TestCloneIsolation(t *testing.T, sim pool.IPoolSimulator, swaps []CloneSwap) {
	t.Helper()
	TestCloneIsolationLimit(t, sim, swaps, nil)
}

// TestCloneIsolationLimit is TestCloneIsolation for a pool that quotes and updates against a pool.SwapLimit:
// newLimit makes a fresh limit for each pool copy's run (nil: no limit).
func TestCloneIsolationLimit(t *testing.T, sim pool.IPoolSimulator, swaps []CloneSwap, newLimit func() pool.SwapLimit) {
	t.Helper()
	if err := CheckCloneIsolationLimit(sim, swaps, newLimit); err != nil {
		t.Fatal(err)
	}
	cloneConcurrent(sim, swaps, newLimit)
}

// CheckCloneIsolation checks that sim.CloneState() is a typed, isolated copy of everything a swap changes:
//
//  1. CloneState returns a new value of sim's concrete type (not nil, so a caller's default clone does not
//     fall back to go-clone's reflective copy).
//  2. The clone quotes exactly like go-clone's reflective copy: the same CalcAmountOut results (or the same error)
//     over a sweep of amounts around each swap, before each UpdateBalance of the sequence applied to both (and the
//     clone is cloned again halfway).
//  3. Swaps (CalcAmountOut + UpdateBalance) on the clone, and on a clone of that clone, leave sim's whole value graph
//     unchanged (compared with a go-clone deep snapshot taken before).
//  4. Swaps on sim leave an earlier clone's whole value graph unchanged.
//
// Every swap must quote without an error on sim's state. sim is left with the swaps applied.
func CheckCloneIsolation(sim pool.IPoolSimulator, swaps []CloneSwap) error {
	return CheckCloneIsolationLimit(sim, swaps, nil)
}

// CheckCloneIsolationLimit is CheckCloneIsolation with a fresh swap limit from newLimit (nil: none) for each pool
// copy's run; the limits are not part of the compared graphs.
func CheckCloneIsolationLimit(sim pool.IPoolSimulator, swaps []CloneSwap, newLimit func() pool.SwapLimit) error {
	lim := func() pool.SwapLimit {
		if newLimit == nil {
			return nil
		}
		return newLimit()
	}
	if len(swaps) == 0 {
		return fmt.Errorf("clone check of %T: no swaps", sim)
	}
	cl := sim.CloneState()
	if cl == nil {
		return fmt.Errorf("CloneState of %T returned nil: DefaultClonePool falls back to go-clone", sim)
	}
	if reflect.TypeOf(cl) != reflect.TypeOf(sim) {
		return fmt.Errorf("CloneState of %T returned a %T", sim, cl)
	}
	if v := reflect.ValueOf(cl); v.Kind() == reflect.Pointer && v.Pointer() == reflect.ValueOf(sim).Pointer() {
		return fmt.Errorf("CloneState of %T returned the pool itself", sim)
	}
	warmQuotes(sim, swaps, lim()) // a pool that caches on quote fills its caches before the snapshots
	orig := goclone.Slowly(sim)
	if err := cloneEquivalence(sim, swaps, lim(), lim()); err != nil {
		return err
	}
	// The sweep swaps on a typed clone: a write it shares with sim, even one that sets the same value every time,
	// shows here, before it could hide inside the snapshot below.
	if err := sameGraph(orig, sim, "the equivalence sweep changed the original"); err != nil {
		return err
	}
	before := goclone.Slowly(sim)
	c := sim.CloneState()
	if err := applySwaps(c, swaps, lim()); err != nil {
		return err
	}
	if err := applySwaps(c.CloneState(), swaps, lim()); err != nil {
		return err
	}
	if err := sameGraph(before, sim, "swaps on a clone changed the original"); err != nil {
		return err
	}
	c = sim.CloneState()
	warmQuotes(c, swaps, lim())
	beforeClone := goclone.Slowly(c)
	if err := applySwaps(sim, swaps, lim()); err != nil {
		return err
	}
	return sameGraph(beforeClone, c, "swaps on the original changed a clone")
}

func warmQuotes(sim pool.IPoolSimulator, swaps []CloneSwap, lim pool.SwapLimit) {
	for _, s := range swaps {
		for _, a := range sweepAmounts(s.AmountIn) {
			_, _ = quote(sim, s.TokenIn, s.TokenOut, a, lim)
		}
	}
}

func sweepAmounts(amount *big.Int) []*big.Int {
	out := make([]*big.Int, 0, len(cloneSweep))
	for _, m := range cloneSweep {
		a := new(big.Int).Mul(amount, big.NewInt(m))
		a.Quo(a, big.NewInt(1000))
		if a.Sign() > 0 {
			out = append(out, a)
		}
	}
	return out
}

func quote(sim pool.IPoolSimulator, tokenIn, tokenOut string, amount *big.Int,
	lim pool.SwapLimit) (*pool.CalcAmountOutResult, error) {
	return sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: new(big.Int).Set(amount)},
		TokenOut:      tokenOut,
		Limit:         lim,
	})
}

func update(sim pool.IPoolSimulator, s CloneSwap, r *pool.CalcAmountOutResult, lim pool.SwapLimit) {
	params := pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: s.TokenIn, Amount: new(big.Int).Set(s.AmountIn)},
		TokenAmountOut: *r.TokenAmountOut,
		SwapInfo:       r.SwapInfo,
		SwapLimit:      lim,
	}
	if r.Fee != nil {
		params.Fee = *r.Fee
	}
	sim.UpdateBalance(params)
}

// quoteSwap quotes one swap; a swap that fails to quote is an error.
func quoteSwap(sim pool.IPoolSimulator, i int, s CloneSwap, lim pool.SwapLimit) (*pool.CalcAmountOutResult, error) {
	r, err := quote(sim, s.TokenIn, s.TokenOut, s.AmountIn, lim)
	if err != nil || r == nil || r.TokenAmountOut == nil {
		return nil, fmt.Errorf("swap %d (%s -> %s, %s) does not quote on %T: %v", i, s.TokenIn, s.TokenOut,
			s.AmountIn, sim, err)
	}
	return r, nil
}

func applySwaps(sim pool.IPoolSimulator, swaps []CloneSwap, lim pool.SwapLimit) error {
	for i, s := range swaps {
		r, err := quoteSwap(sim, i, s, lim)
		if err != nil {
			return err
		}
		update(sim, s, r, lim)
	}
	return nil
}

// cloneEquivalence runs the go-clone copy against limS and the typed clone against limT (both fresh, or both nil).
func cloneEquivalence(sim pool.IPoolSimulator, swaps []CloneSwap, limS, limT pool.SwapLimit) error {
	slow, typed := goclone.Slowly(sim), sim.CloneState()
	for i, s := range swaps {
		if i == len(swaps)/2 {
			typed = typed.CloneState() // a clone of an updated clone carries on alike
		}
		for _, a := range sweepAmounts(s.AmountIn) {
			r1, err1 := quote(slow, s.TokenIn, s.TokenOut, a, limS)
			r2, err2 := quote(typed, s.TokenIn, s.TokenOut, a, limT)
			if (err1 == nil) != (err2 == nil) || (err1 != nil && err1.Error() != err2.Error()) {
				return fmt.Errorf("swap %d amount %s: go-clone copy err %v, typed clone err %v", i, a, err1, err2)
			}
			if !reflect.DeepEqual(r1, r2) {
				return fmt.Errorf("swap %d amount %s: go-clone copy and typed clone quote differently: %s", i, a,
					safeDiff(r1, r2))
			}
		}
		r1, err := quoteSwap(slow, i, s, limS)
		if err != nil {
			return err
		}
		r2, err := quoteSwap(typed, i, s, limT)
		if err != nil {
			return err
		}
		update(slow, s, r1, limS)
		update(typed, s, r2, limT)
	}
	return nil
}

func sameGraph(want, got any, msg string) error {
	if !reflect.DeepEqual(want, got) {
		return fmt.Errorf("%s: %s", msg, safeDiff(want, got))
	}
	return nil
}

// safeDiff is cmp.Diff for the error text; a value cmp cannot walk gives a short note instead of a panic.
func safeDiff(want, got any) (d string) {
	defer func() {
		if r := recover(); r != nil {
			d = fmt.Sprintf("(no diff: %v)", r)
		}
	}()
	return cmp.Diff(want, got, CmpOpts()...)
}

func cloneConcurrent(sim pool.IPoolSimulator, swaps []CloneSwap, newLimit func() pool.SwapLimit) {
	lim := func() pool.SwapLimit {
		if newLimit == nil {
			return nil
		}
		return newLimit()
	}
	clones := make([]pool.IPoolSimulator, 4)
	for i := range clones {
		clones[i] = sim.CloneState()
	}
	var wg sync.WaitGroup
	for _, c := range clones {
		wg.Add(1)
		go func(c pool.IPoolSimulator, l pool.SwapLimit) {
			defer wg.Done()
			for i, s := range swaps {
				if r, err := quoteSwap(c, i, s, l); err == nil {
					update(c, s, r, l)
				}
				_ = c.CloneState()
			}
		}(c, lim())
	}
	for range 4 {
		warmQuotes(sim, swaps, lim())
	}
	wg.Wait()
}
