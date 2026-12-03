package curve

import (
	"github.com/holiman/uint256"

	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// The exact-out search of CryptoSwapMath: Curve get_dx seeds a gallop then a bisection over the
// exact-in leg's own solve, so the answer inverts TryGetDy to the wei.

// dxSearch is CryptoSwapMath.DxSearch, the search state threaded through the helpers.
type dxSearch struct {
	st     *State
	i, j   uint8
	dy     uint256.Int
	d      uint256.Int
	bad    uint256.Int
	good   uint256.Int
	badIn  uint256.Int
	goodIn uint256.Int
	fenced bool
}

// TryGetDx is the smallest raw input dx >= dxMin of coin i whose TryGetDy output reaches dy; (0, false) wherever
// TryGetDy refuses.
//
// port of CryptoSwapMath.tryGetDx.
func TryGetDx(st *State, i, j uint8, dy, dxMin *uint256.Int) (uint256.Int, bool) {
	checkCoins(i, j)
	d, solved := TrySolveReserveD(st)
	if !solved {
		return zero, false
	}
	seed, seeded := dxSeed(st, i, j, dy, &d)
	if !seeded {
		return zero, false
	}
	start := fp.Max(&seed, dxMin)
	return refineDx(st, i, j, dy, &d, &start, dxMin)
}

// dxSeed is Curve get_dx (floored) on a caller-solved d, failing as a value.
//
// port of CryptoSwapMath._dxSeed.
func dxSeed(st *State, i, j uint8, dy, d *uint256.Int) (uint256.Int, bool) {
	bal := [2]uint256.Int{st.Reserve0, st.Reserve1}
	if !dy.Lt(&bal[j]) {
		return zero, false
	}
	bal[j] = fp.Sub(&bal[j], dy)
	xi := toValueUnit(&bal[i], i, st)
	xj := toValueUnit(&bal[j], j, st)
	y, okY := TryGetY(&st.Ann, &st.Gamma, &xj, d)
	if !okY {
		return zero, false
	}
	if y.Gt(&xi) {
		v := fp.Sub(&y, &xi)
		return fromValueUnit(&v, i, st), true
	}
	return zero, true
}

// refineDx is the search from the get_dx seed: gallop, then bisection.
//
// port of CryptoSwapMath._refineDx.
func refineDx(st *State, i, j uint8, dy, d, seed, dxMin *uint256.Int) (uint256.Int, bool) {
	s := dxSearch{st: st, i: i, j: j, dy: *dy, d: *d, bad: *seed, good: *seed}
	reaches, inDomain, xi := probeDx(&s, seed)
	if reaches || !inDomain {
		s.goodIn, s.fenced = xi, !reaches
		gallopDown(&s, dxMin)
	} else {
		s.badIn = xi
		gallopUp(&s)
	}
	bisectDx(&s)
	if s.fenced {
		return zero, false
	}
	return s.good, true
}

// gallopDown walks s.good down to an in-domain input that falls short, or to dxMin.
//
// port of CryptoSwapMath._gallopDown.
func gallopDown(s *dxSearch, dxMin *uint256.Int) {
	seed := s.good
	// for (uint256 step = 1; s.good != dxMin; step <<= 1): a shift is never checked, it wraps to zero
	step := one
	for !s.good.Eq(dxMin) {
		// probe = seed > dxMin + step ? seed - step : dxMin
		lim := fp.Add(dxMin, &step)
		var probe uint256.Int
		if seed.Gt(&lim) {
			probe = fp.Sub(&seed, &step)
		} else {
			probe = *dxMin
		}
		reaches, inDomain, xi := probeDx(s, &probe)
		if !reaches && !(s.fenced && !inDomain) { //nolint:staticcheck // the source's own condition
			s.bad, s.badIn = probe, xi
			return
		}
		s.good, s.goodIn, s.fenced = probe, xi, !reaches
		step.Lsh(&step, 1)
	}
	s.bad = s.good
}

// gallopUp walks s.bad up to an input that reaches dy or lies past the y solve's domain.
//
// port of CryptoSwapMath._gallopUp.
func gallopUp(s *dxSearch) {
	seed := s.bad
	for step := one; ; step.Lsh(&step, 1) {
		probe := fp.Add(&seed, &step)
		reaches, inDomain, xi := probeDx(s, &probe)
		if reaches || !inDomain {
			s.good, s.goodIn, s.fenced = probe, xi, !reaches
			return
		}
		s.bad, s.badIn = probe, xi
	}
}

// bisectDx bisects (s.bad, s.good); while fenced, a probe past the domain lowers the fence.
//
// port of CryptoSwapMath._bisectDx.
func bisectDx(s *dxSearch) {
	for {
		w := fp.Sub(&s.good, &s.bad)
		if !w.Gt(&one) {
			return
		}
		h := fp.Div(&w, &two)
		mid := fp.Add(&s.bad, &h)
		reaches, inDomain, xi := probeDx(s, &mid)
		if reaches || (s.fenced && !inDomain) {
			s.good, s.goodIn, s.fenced = mid, xi, !reaches
		} else {
			s.bad, s.badIn = mid, xi
		}
	}
}

// probeDx probes dx, read from s.bad or s.good when it leaves the same IN balance.
//
// port of CryptoSwapMath._probeDx.
func probeDx(s *dxSearch, dx *uint256.Int) (reaches, inDomain bool, xi uint256.Int) {
	in := &s.st.Reserve1
	if s.i == 0 {
		in = &s.st.Reserve0
	}
	b := fp.Add(in, dx)
	xi = toValueUnit(&b, s.i, s.st)
	if xi.Eq(&s.badIn) {
		return false, true, xi
	}
	if xi.Eq(&s.goodIn) {
		return !s.fenced, !s.fenced, xi
	}
	reaches, inDomain = reachesAt(s.st, s.i, s.j, &s.dy, &s.d, dx, &xi)
	return reaches, inDomain, xi
}

// reachesAt is the exact-in leg at the IN balance xi against dy, the y solve's domain verdict kept apart.
//
// port of CryptoSwapMath._reachesAt.
func reachesAt(st *State, i, j uint8, dy, d, dx, xi *uint256.Int) (reaches, inDomain bool) {
	y, inDomain := TryGetY(&st.Ann, &st.Gamma, xi, d)
	if !inDomain {
		return false, false
	}
	got, priced := TryDyAtY(st, i, j, dx, &y)
	return priced && !got.Lt(dy), true
}
