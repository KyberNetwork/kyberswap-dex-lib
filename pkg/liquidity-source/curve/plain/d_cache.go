package plain

import (
	"time"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/shared"
)

// dCache holds D for xp at amp, or the error solving for it. Swaps without a given D, the virtual price and the
// D0 of the liquidity functions all solve the same invariant of the current reserves, and D only changes with the
// reserves (or rates, or A), so it is solved once per pool state instead of once per quote.
type dCache struct {
	ok  bool
	n   int
	xp  [shared.MaxTokenCount]uint256.Int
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

// aRamping reports whether A changes with time, so that no D may be cached for it.
func (t *PoolSimulator) aRamping() bool {
	return t.extra.FutureA == nil || t.extra.FutureATime > t.unixNow()
}

// cacheD caches D for the current reserves. Call it whenever they change. It caches nothing while A is ramping,
// nor when solving panics (getD's checked multiplications overflow on degenerate states): quotes then solve and
// fail as they did before, and the constructor or writer does not panic where it did not.
func (t *PoolSimulator) cacheD() {
	c := &t.dCache
	c.ok = false
	if t.aRamping() {
		return
	}
	defer func() {
		if recover() != nil {
			c.ok = false
		}
	}()
	xp := xpMem(t.extra.RateMultipliers, t.balances())
	c.err = t.getD(xp, t.extra.FutureA, &c.d)
	c.n = copy(c.xp[:], xp)
	c.amp.Set(t.extra.FutureA)
	c.ok = true
}

// cachedD returns D of xp at amp, or the error solving for it, when cached, and (nil, nil) when not. D depends only
// on xp and amp (A precision and the coin count are fixed), so the key is checked in full rather than trusting every
// reserve change to call cacheD: meta pools write their base pool's reserves directly, and A may ramp.
func (t *PoolSimulator) cachedD(xp []uint256.Int, amp *uint256.Int) (*uint256.Int, error) {
	c := &t.dCache
	if !c.ok || len(xp) != c.n || amp == nil || !amp.Eq(&c.amp) {
		return nil, nil
	}
	for i := range xp {
		if !c.xp[i].Eq(&xp[i]) {
			return nil, nil
		}
	}
	if c.err != nil {
		return nil, c.err
	}
	return &c.d, nil
}

// currentD sets D to D of xp at amp, from the cache when it holds them, else solving for it. It only reads the
// cache, so quotes stay free of writes.
func (t *PoolSimulator) currentD(xp []uint256.Int, amp *uint256.Int, D *uint256.Int) error {
	if d, err := t.cachedD(xp, amp); err != nil {
		return err
	} else if d != nil {
		D.Set(d)
		return nil
	}
	return t.getD(xp, amp, D)
}
