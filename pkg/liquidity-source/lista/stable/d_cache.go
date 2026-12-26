package stable

import (
	"github.com/holiman/uint256"
)

// dCache holds D of the pool's balances at A. Every quote solves the invariant of the current balances before it
// solves for y, and D changes only with the balances and A, so it is solved once, when the pool is made, instead
// of once per quote. UpdateBalance drops it: a state a swap changed is usually quoted a few times only, and
// solving it then would cost more than it saves. Only a D that solved is kept,
// so a quote whose D fails solves and fails as before. The balances and A are its key, checked on every use: while
// A ramps, or for balances written any other way, D is solved as before.
type dCache struct {
	ok bool
	n  int
	xp [maxCoins]uint256.Int
	a  uint256.Int
	d  uint256.Int
}

// cacheD solves D for the current balances at the current A, and keeps it if it solved.
func (t *PoolSimulator) cacheD() {
	c := &t.dCache
	c.ok = false
	if len(t.reserves) > maxCoins {
		return
	}
	defer func() {
		if recover() != nil {
			c.ok = false
		}
	}()
	xp := c.xp[:len(t.reserves)]
	if err := t.xpMem(t.reserves, xp); err != nil {
		return
	}
	a, err := t._A()
	if err != nil {
		return
	}
	if err := t.getD(xp, &a, &c.d); err != nil {
		return
	}
	c.n = len(xp)
	c.a.Set(&a)
	c.ok = true
}

// get returns D of xp at a when cached, and nil when not.
func (c *dCache) get(xp []uint256.Int, a *uint256.Int) *uint256.Int {
	if !c.ok || c.n != len(xp) || !c.a.Eq(a) {
		return nil
	}
	for i := range xp {
		if !c.xp[i].Eq(&xp[i]) {
			return nil
		}
	}
	return &c.d
}
