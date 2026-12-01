package plain

import (
	"slices"
	"sync/atomic"

	"github.com/holiman/uint256"
)

// dMemoEntry is one finished getD call: its full input (xp, amp, A precision) and its output D.
// Entries are immutable once published.
type dMemoEntry struct {
	xp         []uint256.Int
	a          uint256.Int
	aPrecision uint256.Int
	d          uint256.Int
}

// dMemo holds the last successful getD for the pool's current reserves. Many quotes against one pool state
// (virtual price, the D0 of calc_token_amount and calc_withdraw_one_coin, swaps without a cached D) all solve the
// same invariant; the memo returns the stored D only when every input matches exactly, so the result is the same
// value getD would compute. Clones may share a memo: an entry is keyed by its whole input, never by identity.
type dMemo struct {
	last atomic.Pointer[dMemoEntry]
}

func (e *dMemoEntry) matches(xp []uint256.Int, a, aPrecision *uint256.Int) bool {
	return e.a == *a && e.aPrecision == *aPrecision && slices.Equal(e.xp, xp)
}

// getDCurrent is getD for the pool's current-state xp, memoized. Use it only where xp is built from the current
// reserves, so that varying trial balances (D1, D2) do not evict the shared entry.
func (t *PoolSimulator) getDCurrent(xp []uint256.Int, a *uint256.Int, D *uint256.Int) error {
	aPrecision := t.staticExtra.APrecision
	if t.dMemo == nil || a == nil || aPrecision == nil {
		return t.getD(xp, a, D)
	}
	if e := t.dMemo.last.Load(); e != nil && e.matches(xp, a, aPrecision) {
		D.Set(&e.d)
		return nil
	}
	if err := t.getD(xp, a, D); err != nil {
		return err
	}
	t.dMemo.last.Store(&dMemoEntry{xp: slices.Clone(xp), a: *a, aPrecision: *aPrecision, d: *D})
	return nil
}
