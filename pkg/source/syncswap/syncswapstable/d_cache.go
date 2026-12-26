package syncswapstable

import (
	"math/big"
)

// dCache holds D of the pool's precision-adjusted reserves, in both token orders. Every quote solves D of the
// current reserves before it solves for y, and D changes only with the reserves, so it is solved once, when the
// pool is made, instead of once per quote. UpdateBalance drops it: a state a swap changed is usually quoted a few
// times only, and solving it then would cost more than it saves. A cache is never changed once made, so a clone and its original may share it; the reserves are its key, checked on
// every use, so a state written any other way is solved as before.
type dCache struct {
	xp [2][2]*big.Int // adjusted (in, out) reserves, token 0 in, then token 1 in
	d  [2]*big.Int
}

// newDCache solves D for reserves. It returns nil where solving panics, so a quote then panics as it did.
func newDCache(reserves, multipliers []*big.Int) (c *dCache) {
	if len(reserves) != 2 || len(multipliers) != 2 {
		return nil
	}
	for i := range reserves {
		if reserves[i] == nil || multipliers[i] == nil {
			return nil
		}
	}
	defer func() {
		if recover() != nil {
			c = nil
		}
	}()
	c = &dCache{}
	for k := range c.xp {
		in, out := k, 1-k
		c.xp[k][0] = new(big.Int).Mul(reserves[in], multipliers[in])
		c.xp[k][1] = new(big.Int).Mul(reserves[out], multipliers[out])
		c.d[k] = new(big.Int).Set(computeDFromAdjustedBalances(new(big.Int).Set(c.xp[k][0]),
			new(big.Int).Set(c.xp[k][1])))
	}
	return c
}

// get returns D of the adjusted reserves (xpIn, xpOut) when cached, and nil when not. The D is new, so the caller
// may change it.
func (c *dCache) get(xpIn, xpOut *big.Int) *big.Int {
	if c == nil {
		return nil
	}
	for k := range c.xp {
		if c.xp[k][0].Cmp(xpIn) == 0 && c.xp[k][1].Cmp(xpOut) == 0 {
			return new(big.Int).Set(c.d[k])
		}
	}
	return nil
}
