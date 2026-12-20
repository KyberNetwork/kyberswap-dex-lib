package stable

import (
	"github.com/holiman/uint256"
)

// invariantEntry is the invariant of the pool's upscaled balances, or the error computing it. The invariant
// depends only on those balances, the amp and the pool type, so it is computed once, when the pool is made,
// instead of once per quote. UpdateState drops it: a state a swap changed is usually quoted a few times only, and
// computing it then would cost more than it saves. An entry is never changed once made, so a clone and its
// original may share it; the balances are its key, checked on every use, so reserves written any other way are
// computed as before.
type invariantEntry struct {
	balances  []uint256.Int
	invariant uint256.Int
	err       error
}

// cacheInvariant computes the invariant of the current reserves. It caches nothing where upscaling them fails
// or computing it panics, so a quote then fails or panics as it did.
func (s *PoolSimulator) cacheInvariant() {
	s.invariant = nil
	defer func() {
		if recover() != nil {
			s.invariant = nil
		}
	}()
	if s.amp == nil || len(s.scalingFactors) < len(s.Info.Reserves) {
		return
	}
	balances, err := _upscaleArray(s.Info.Reserves, s.scalingFactors)
	if err != nil {
		return
	}
	e := &invariantEntry{balances: make([]uint256.Int, len(balances))}
	for i, b := range balances {
		e.balances[i].Set(b)
	}
	inv, err := calculateInvariant(s.poolType, s.poolTypeVer, s.amp, balances)
	if e.err = err; err == nil {
		e.invariant.Set(inv)
	}
	s.invariant = e
}

// invariantOf returns calculateInvariant of balances, from the cache when it holds them. The invariant is new, so
// the caller may change it.
func (s *PoolSimulator) invariantOf(balances []*uint256.Int) (*uint256.Int, error) {
	if e := s.invariant; e != nil && len(e.balances) == len(balances) {
		hit := true
		for i := range balances {
			if !e.balances[i].Eq(balances[i]) {
				hit = false
				break
			}
		}
		if hit {
			if e.err != nil {
				return nil, e.err
			}
			return new(uint256.Int).Set(&e.invariant), nil
		}
	}
	return calculateInvariant(s.poolType, s.poolTypeVer, s.amp, balances)
}
