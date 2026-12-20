package syncswapv2stable

import (
	"math/big"

	"github.com/holiman/uint256"
)

// dCache holds D of the pool's precision-adjusted reserves, in both token orders, at A. Every quote solves D of
// the current reserves before it solves for y, and D changes only with the reserves and A, so it is solved once, when the
// pool is made, instead of once per quote. UpdateBalance drops it: a state a swap changed is usually quoted a few
// times only, and solving it then would cost more than it saves. A cache is never changed once made, so a clone and its original may share it; the reserves and A are its
// key, checked on every use, so a state written any other way is solved as before.
type dCache struct {
	xp [2][2]uint256.Int // adjusted (in, out) reserves, token 0 in, then token 1 in
	a  uint256.Int
	d  [2]uint256.Int
}

// newDCache solves D for reserves. It returns nil where a quote would not reach D, or solving panics, so a quote
// then does what it did.
func newDCache(reserves []*big.Int, multipliers []*uint256.Int, a *uint256.Int) (c *dCache) {
	if len(reserves) != 2 || len(multipliers) != 2 || a == nil || multipliers[0] == nil || multipliers[1] == nil {
		return nil
	}
	defer func() {
		if recover() != nil {
			c = nil
		}
	}()
	c = &dCache{}
	c.a.Set(a)
	for k := range c.xp {
		in, out := k, 1-k
		rIn, overflowIn := uint256.FromBig(reserves[in])
		rOut, overflowOut := uint256.FromBig(reserves[out])
		if overflowIn || overflowOut {
			return nil
		}
		c.xp[k][0].Mul(rIn, multipliers[in])
		c.xp[k][1].Mul(rOut, multipliers[out])
		x0, x1, aa := c.xp[k][0], c.xp[k][1], c.a
		c.d[k].Set(computeDFromAdjustedBalances(&x0, &x1, &aa))
	}
	return c
}

// get returns D of the adjusted reserves (xpIn, xpOut) at a when cached, and nil when not. The D is new, so the
// caller may change it.
func (c *dCache) get(xpIn, xpOut, a *uint256.Int) *uint256.Int {
	if c == nil || a == nil || !c.a.Eq(a) {
		return nil
	}
	for k := range c.xp {
		if c.xp[k][0].Eq(xpIn) && c.xp[k][1].Eq(xpOut) {
			return new(uint256.Int).Set(&c.d[k])
		}
	}
	return nil
}
