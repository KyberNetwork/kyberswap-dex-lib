package btrprop

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Bounds on ImpactFloorLib (dex-evm, pool storageVersion 15): the impact floor and follow-on
// toll on an edge leg's executed price. The test checks them against the contract's vectors.

const (
	impactQ = 1_000_000
	// impactMaxDispersionPbps is PoolConstantsLib.MAX_DISPERSION_PBPS.
	impactMaxDispersionPbps = 900_000
	// params() field shifts inside the u80 (ImpactFloorLib.P_*).
	pLam = 13
	pCap = 20
	pH   = 24
	pDz  = 28
	pKb  = 45
	pUd  = 72
)

var (
	impactQInt  = uint256.NewInt(impactQ)
	impactScale = uint256.NewInt(1_000_000_000_000)
	// Q^4 = 10^24.
	impactQ4Int = uint256.MustFromDecimal("1000000000000000000000000")
	one         = uint256.NewInt(1)
)

// ifF is ImpactFloorLib._f: F(max(a - dz, 0)), F(a) = a^4 up to Q, linear past it.
func ifF(a, dz *uint256.Int) uint256.Int {
	var t uint256.Int
	if !a.Gt(dz) {
		return t
	}
	t.Sub(a, dz)
	if t.Cmp(impactQInt) <= 0 {
		var t2, t4 uint256.Int
		t2.Mul(&t, &t)
		t4.Mul(&t2, &t2)
		return t4
	}
	var d, q4 uint256.Int
	d.Sub(&t, impactQInt)
	d.Mul(&d, uint256.NewInt(4_000_000_000_000_000_000))
	q4.Set(impactQ4Int)
	d.Add(&d, &q4)
	return d
}

func ifSubU64(a, b uint64) uint64 {
	if a > b {
		return a - b
	}
	return 0
}

// floorAdjRatio bounds a leg's price adjustment (as a fraction of mark) over the quote window,
// returned as num/den and capped at MAX_DISPERSION_PBPS.
//   - Floor: c <= F(m + u) - F(m) (the carried |D| only decays), g10 <= g10 at tExec. A nil or
//     zero vol is an unknown size and takes u = Q.
//   - used is what this route already moved through the leg. It adds to m, and it has armed the
//     follow-on toll: spread*Kb/20, times 1 + min(m, 3*ud)/ud (ImpactFloorLib._toll at dt = 0).
//
// A toll armed by someone else's swap or a keeper push after the sample is not priced.
func floorAdjRatio(fl *FloorLeg, vol, used *uint256.Int, spread, tExec uint64) (num, den uint256.Int) {
	den.SetUint64(1)
	if fl == nil || fl.A == 0 {
		return num, den
	}
	u, m := bookPpm(vol, fl.Book), uint256.Int{}
	if vol == nil || vol.IsZero() {
		u.SetUint64(impactQ)
	}
	routed := used != nil && !used.IsZero()
	if routed {
		m = bookPpm(used, fl.Book)
	}
	m.AddUint64(&m, uint64(fl.M0))
	if m.Gt(impactQInt) {
		m.Set(impactQInt)
	}
	var x, dz uint256.Int
	x.Add(&m, &u)
	dz.SetUint64(uint64(fl.Dz))
	c, fm := ifF(&x, &dz), ifF(&m, &dz)
	if c.Sub(&c, &fm); !c.IsZero() {
		g10 := 10 + uint64(fl.Lam)*min(ifSubU64(tExec, fl.FloorAt), uint64(fl.Cap))
		num.Mul(&c, uint256.NewInt(uint64(fl.A)*g10))
		den.Mul(&u, impactQ4Int)
	}
	if routed && fl.Kb != 0 {
		var tn, td uint256.Int
		tn.SetUint64(spread * uint64(fl.Kb))
		td.SetUint64(20_000_000)
		if ud := uint64(fl.Ud) * 1000; ud != 0 {
			tn.Mul(&tn, uint256.NewInt(ud+min(m.Uint64(), 3*ud)))
			td.Mul(&td, uint256.NewInt(ud))
		}
		// Sum in 1e12 fixed point: a common denominator would overflow floorFactor's products.
		var toll uint256.Int
		big256.MulDivUp(&num, &num, impactScale, &den)
		big256.MulDivUp(&toll, &tn, impactScale, &td)
		num.Add(&num, &toll)
		den.Set(impactScale)
	}
	var lhs, rhs uint256.Int
	lhs.Mul(&num, impactQInt)
	rhs.Mul(&den, uint256.NewInt(impactMaxDispersionPbps))
	if lhs.Gt(&rhs) {
		num.SetUint64(impactMaxDispersionPbps)
		den.Set(impactQInt)
	}
	return num, den
}

// bookPpm is vol over the leg's book in ppm, capped at Q. An unknown or empty book reads Q.
func bookPpm(vol, book *uint256.Int) (u uint256.Int) {
	if vol == nil || book == nil || book.IsZero() {
		return *u.Set(impactQInt)
	}
	u.Mul(vol, impactQInt)
	u.Div(&u, book)
	if u.Gt(impactQInt) {
		u.Set(impactQInt)
	}
	return u
}
