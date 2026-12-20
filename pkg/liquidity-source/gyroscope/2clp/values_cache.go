package gyro2clp

import (
	"github.com/holiman/uint256"
)

// valuesEntry holds the invariant and the two virtual parameters of the pool's upscaled balances (token 0's,
// token 1's), or the error finding them. They depend on those balances and the fixed sqrt parameters only, so they
// are found once, when the pool is made, instead of once per quote. UpdateBalance drops them: a state a swap
// changed is usually quoted a few times only, and finding them then would cost more than it saves. An entry is
// never changed once made, so a clone and its original may share it; the balances are its key, checked on every
// use, so reserves written any other way are handled as before.
type valuesEntry struct {
	balances  [2]uint256.Int
	invariant uint256.Int
	virtual   [2]uint256.Int
	err       error
}

// cacheValues finds the values of the current reserves. It caches nothing where a quote would fail before
// finding them, nor when finding them panics, so a quote then fails or panics as it did.
func (s *PoolSimulator) cacheValues() {
	s.values = nil
	defer func() {
		if recover() != nil {
			s.values = nil
		}
	}()
	if len(s.Info.Reserves) != 2 || len(s.scalingFactors) != 2 || len(s.sqrtParameters) != 2 {
		return
	}
	e := &valuesEntry{}
	for i := range e.balances {
		b, overflow := uint256.FromBig(s.Info.Reserves[i])
		if overflow {
			return
		}
		b, err := s._upscale(b, s.scalingFactors[i])
		if err != nil {
			return
		}
		e.balances[i].Set(b)
	}
	b0, b1 := e.balances[0], e.balances[1]
	inv, vp, err := s.currentValues([]*uint256.Int{&b0, &b1})
	if e.err = err; err == nil {
		e.invariant.Set(inv)
		e.virtual[0].Set(vp[0])
		e.virtual[1].Set(vp[1])
	}
	s.values = e
}

// currentValues is the invariant and the virtual parameters of balances (token 0's, token 1's).
func (s *PoolSimulator) currentValues(balances []*uint256.Int) (*uint256.Int, []*uint256.Int, error) {
	currentInvariant, err := Gyro2CLPMath._calculateInvariant(balances, s.sqrtParameters[0], s.sqrtParameters[1])
	if err != nil {
		return nil, nil, err
	}
	virtualParam, err := s._getVirtualParameters(s.sqrtParameters, currentInvariant)
	if err != nil {
		return nil, nil, err
	}
	return currentInvariant, virtualParam, nil
}

// cachedValues returns currentValues of balances when cached, and ok false when not. The values are new, so the
// caller may change them.
func (s *PoolSimulator) cachedValues(balances []*uint256.Int) (*uint256.Int, []*uint256.Int, error, bool) {
	e := s.values
	if e == nil || !e.balances[0].Eq(balances[0]) || !e.balances[1].Eq(balances[1]) {
		return nil, nil, nil, false
	}
	if e.err != nil {
		return nil, nil, e.err, true
	}
	return new(uint256.Int).Set(&e.invariant),
		[]*uint256.Int{new(uint256.Int).Set(&e.virtual[0]), new(uint256.Int).Set(&e.virtual[1])}, nil, true
}
