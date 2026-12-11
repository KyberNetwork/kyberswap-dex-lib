package meta

import (
	"time"

	"github.com/holiman/uint256"
)

// maxCoins is the meta pool's coin count: its own coin and the base pool's LP token.
const maxCoins = 2

// dCache holds the meta pool's own D for xp at amp, or the error solving for it. Every swap through the meta pool
// solves D for the current xp, which only changes with the meta reserves, the base pool's virtual price or A, so it
// is solved once per state instead of once per quote.
type dCache struct {
	ok  bool
	n   int
	xp  [maxCoins]uint256.Int
	amp uint256.Int
	d   uint256.Int
	err error
}

func (t *PoolSimulator) unixNow() int64 {
	if t.now != nil {
		return t.now()
	}
	return time.Now().Unix()
}

// cacheD caches D for the current meta reserves and base virtual price. Call it whenever they change. It caches
// nothing while A is ramping (A then changes with time), when the base pool fails its virtual price, or when solving
// panics: quotes then solve and fail as they did before.
func (t *PoolSimulator) cacheD() {
	c := &t.dCache
	c.ok = false
	if t.basePool == nil || t.FutureA == nil || t.FutureATime > t.unixNow() || len(t.Reserves) > maxCoins {
		return
	}
	defer func() {
		if recover() != nil {
			c.ok = false
		}
	}()
	bVPrice, _, err := t.basePool.GetVirtualPrice()
	if err != nil {
		return
	}
	vPrice, overflow := uint256.FromBig(bVPrice)
	if overflow {
		return
	}
	xp, _ := t._xp_mem(t.Reserves, vPrice)
	d, err := t._get_D(xp, t.FutureA)
	c.err = err
	if d != nil {
		c.d.Set(d)
	}
	c.n = len(xp)
	for i := range xp {
		c.xp[i].Set(xp[i])
	}
	c.amp.Set(t.FutureA)
	c.ok = true
}

// currentD is _get_D, served from the cache when xp and a equal the cached key. D depends only on xp and a (A
// precision is fixed), so the key is checked in full: the base pool changes without the meta pool knowing. The
// returned D is shared and must not be changed.
func (t *PoolSimulator) currentD(xp []*uint256.Int, a *uint256.Int) (*uint256.Int, error) {
	c := &t.dCache
	if !c.ok || len(xp) != c.n || a == nil || !a.Eq(&c.amp) {
		return t._get_D(xp, a)
	}
	for i := range xp {
		if !c.xp[i].Eq(xp[i]) {
			return t._get_D(xp, a)
		}
	}
	if c.err != nil {
		return nil, c.err
	}
	return &c.d, nil
}
