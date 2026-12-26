package gyroeclp

import (
	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
)

// invariantCache holds the invariant of the upscaled balances, or the error solving for it. The invariant
// depends on the balances and the pool's fixed parameters only, so it is solved once, when the pool is made,
// instead of once per quote. UpdateBalance drops it: a state a swap changed is usually quoted a few times only,
// and solving it then would cost more than it saves. The balances are the key, checked on every quote, so
// reserves written any other way are solved as before.
type invariantCache struct {
	ok       bool
	balances [2]uint256.Int
	x, y     int256.Int
	err      error
}

// cacheInvariant solves the invariant for the pool's reserves. It caches nothing where a quote would fail
// before solving, nor when solving panics, so a quote then fails or panics as it did.
func (s *PoolSimulator) cacheInvariant() {
	c := &s.invariant
	c.ok = false
	defer func() {
		if recover() != nil {
			c.ok = false
		}
	}()
	if len(s.Info.Reserves) != 2 || len(s.scalingFactors) != 2 {
		return
	}
	var balances [2]*uint256.Int
	for i := range balances {
		b, overflow := uint256.FromBig(s.Info.Reserves[i])
		if overflow {
			return
		}
		b, err := _upscale(b, s.scalingFactors[i])
		if err != nil {
			return
		}
		balances[i] = b
	}
	p, dp := s.reconstructECLPParams()
	inv, invErr, err := GyroECLPMath.calculateInvariantWithError(balances[:], p, dp)
	c.balances[0].Set(balances[0])
	c.balances[1].Set(balances[1])
	c.err = err
	if err == nil {
		c.x.Add(inv, new(int256.Int).Mul(GyroECLPMath._number_2, invErr))
		c.y.Set(inv)
	}
	c.ok = true
}

// cachedInvariant returns the invariant vector of balances (token0's, token1's), or the error solving for it,
// when cached, and (nil, nil) when not. The vector is new, so the caller may change it.
func (s *PoolSimulator) cachedInvariant(balances []*uint256.Int) (*vector2, error) {
	c := &s.invariant
	if !c.ok || !c.balances[0].Eq(balances[0]) || !c.balances[1].Eq(balances[1]) {
		return nil, nil
	}
	if c.err != nil {
		return nil, c.err
	}
	return &vector2{X: new(int256.Int).Set(&c.x), Y: new(int256.Int).Set(&c.y)}, nil
}
