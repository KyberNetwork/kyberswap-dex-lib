package saddle

import (
	"github.com/holiman/uint256"
)

// dCache holds D of the pool's balances at A, or the error solving for it. Every swap quote solves the invariant of
// the current balances before it solves for y, and D changes only with the balances and A, so it is solved once,
// when the pool is made, instead of once per quote. UpdateBalance drops it: a state a swap changed is usually
// quoted a few times only, and solving it then would cost more than it saves. The balances and A are its key,
// checked on every use: while A ramps, or for balances written any other way, D is solved as before.
type dCache struct {
	ok  bool
	n   int
	xp  [maxTokens]uint256.Int
	a   uint256.Int
	d   uint256.Int
	err error
}

// cacheD solves D for the current balances at the current A. It caches nothing where a swap quote would fail before
// solving, nor when solving panics, so a quote then fails or panics as it did.
func (t *PoolSimulator) cacheD() {
	c := &t.dCache
	c.ok = false
	if len(t.reserves) > maxTokens || len(t.Multipliers) < len(t.reserves) {
		return
	}
	defer func() {
		if recover() != nil {
			c.ok = false
		}
	}()
	a, err := getAPrecise(t.FutureATime, &t.FutureA, t.InitialATime, &t.InitialA)
	if err != nil {
		return
	}
	xp := c.xp[:len(t.reserves)]
	if err := xpMem(t.reserves, t.Multipliers, xp); err != nil {
		return
	}
	c.n = len(xp)
	c.a.Set(&a)
	c.err = getD(xp, &a, &c.d)
	c.ok = true
}

// get returns D of xp at a, or the error solving for it, and whether it is cached. A nil cache holds nothing.
func (c *dCache) get(xp []uint256.Int, a *uint256.Int) (*uint256.Int, error, bool) {
	if c == nil || !c.ok || c.n != len(xp) || !c.a.Eq(a) {
		return nil, nil, false
	}
	for i := range xp {
		if !c.xp[i].Eq(&xp[i]) {
			return nil, nil, false
		}
	}
	return &c.d, c.err, true
}
