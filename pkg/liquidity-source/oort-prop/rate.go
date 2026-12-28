package oortprop

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	lambdaScale = 1 << 58
	linearScale = 1 << 60
)

var (
	q58    = uint256.Int{lambdaScale}
	q60    = uint256.Int{linearScale}
	q124   = uint256.Int{0, 1 << 60}
	offset = uint256.Int{0, 29 << 55} // (29/32) * Q124
)

// Value operations keep the formulae below free of mutable aliases.
// The shifted polynomial deliberately wraps at 256 bits like EVM words.
func add(a, b uint256.Int) uint256.Int      { return *a.Add(&a, &b) }
func sub(a, b uint256.Int) uint256.Int      { return *a.Sub(&a, &b) }
func mul(a, b uint256.Int) uint256.Int      { return *a.Mul(&a, &b) }
func div(a, b uint256.Int) uint256.Int      { return *a.Div(&a, &b) }
func shl(a uint256.Int, n uint) uint256.Int { return *a.Lsh(&a, n) }
func shr(a uint256.Int, n uint) uint256.Int { return *a.Rsh(&a, n) }
func absDiff(a, b uint256.Int) uint256.Int {
	if a.Lt(&b) {
		return sub(b, a)
	}
	return sub(a, b)
}

// Every quotient in the rate calculation fits in 256 bits after validation.
func mulDiv(a, b, d uint256.Int) uint256.Int { return *big256.MulDivDown(&a, &a, &b, &d) }

func (p CurveParameters) valid() bool {
	if p.Lambda2X58 < (lambdaScale+9)/10 || p.Lambda2X58 > p.Lambda1X58 || p.Lambda1X58 > 32*lambdaScale ||
		p.LinearCoefficientX60 > 1003*linearScale/1000 || p.AlphaX60 > linearScale/400 ||
		p.LinearCoefficientX60 < (399*linearScale+399)/400+p.AlphaX60 {
		return false
	}
	if p.LinearCoefficientX60 < linearScale {
		return true
	}
	// Marginal spread at the inventory limits and at parity respectively.
	// Each product contains at most three uint64 factors and a small constant.
	l, t, a := uint256.Int{p.LinearCoefficientX60}, uint256.Int{p.Lambda1X58}, uint256.Int{p.AlphaX60}
	extreme := mul(l, sub(l, a))
	limit := add(mul(q60, q60), shl(mul(a, t), 2))
	sum := add(q58, t)
	parity := mul(sub(l, q60), mul(sum, sum))
	bound := mul(mul(a, q58), add(q58, mul(*big256.U3, t)))
	return !extreme.Gt(&limit) && parity.Lt(&bound)
}

type invariant struct {
	left, right  uint256.Int
	g, h         uint256.Int
	base, rightB uint256.Int
	// Level coefficients retain the exact values before Q132/Q124 rounding.
	gx, hy, pt, nLeft, nRight uint256.Int
}

func newInvariant(c CurveParameters, ppm uint16) invariant {
	t, right, p := uint256.Int{c.Lambda1X58}, uint256.Int{c.Lambda2X58}, uint256.Int{c.AlphaX60}
	sum := add(q58, t)
	w := mul(sum, sum)
	pt := mul(p, t)
	hy := add(mul(q60, w), mul(pt, q58))
	den := mul(uint256.Int{1_000_000}, w)
	// Adjust L once, rounding the surcharge to the nearest Q60 unit.
	shift := div(add(mul(uint256.Int{uint64(ppm)}, hy), shr(den, 1)), den)
	l := sub(uint256.Int{c.LinearCoefficientX60}, shift)
	gx := sub(mul(l, w), mul(mul(p, q58), add(sum, t)))
	n := func(i uint256.Int) uint256.Int {
		return add(add(mul(q60, q58), pt), mul(add(shl(q58, 1), i), sub(l, p)))
	}
	nLeft, nRight := n(t), n(right)
	// p < 2^52 and t <= 2^63, so p*t² << 72 fits a word.
	num := shl(mul(pt, t), 72)
	base := div(num, w)
	rightB := base
	if t != right {
		rightB = mulDiv(num, nLeft, mul(w, nRight))
	}
	return invariant{
		left: t, right: right, base: base, rightB: rightB,
		gx: gx, hy: hy, pt: pt, nLeft: nLeft, nRight: nRight,
		g: add(shl(sub(l, p), 64), shr(base, 8)),
		h: add(q124, div(shl(pt, 122), w)),
	}
}

type rateTerms struct {
	j, n, muN, delta, eta, e, k, scale uint256.Int
}

// rateTerms follows PairQuoteMath in swap order. Keep the intermediate
// Q132 floors before scaling into Q124, especially across the diagonal.
func (p *pair) rateTerms(c *invariant, w, r uint256.Int, exactIn bool) rateTerms {
	x, y := p.x, p.y
	m := mul(q58, add(x, w))
	if y.Gt(&w) {
		m = add(m, mul(r, sub(y, w)))
	}
	b := c.base
	if r != c.left {
		b = c.rightB
	}
	var z rateTerms
	if x.Lt(&y) && r != c.left {
		d := sub(y, x)
		z.delta = mulDiv(q124, d, w)
		h := mulDiv(c.base, mul(q58, d), add(mul(q58, x), mul(c.left, y)))
		z.eta = shr(mulDiv(h, d, w), 8)
	} else {
		d := mul(q58, absDiff(x, y))
		j := mulDiv(b, d, m)
		n := mulDiv(j, d, add(mul(q58, x), mul(r, y)))
		z.j = shr(j, 8)
		if x.Lt(&y) {
			z.j.Neg(&z.j)
		}
		z.n = shr(n, 8)
		z.muN = shr(mul(n, r), 66)
	}
	z.e = shr(mulDiv(b, mul(q58, w), m), 8)
	slope := q58
	if exactIn {
		slope = r
	}
	z.k = mulDiv(mul(slope, w), q124, m)
	tail := shr(mul(*big256.U3, z.k), 5)
	switch {
	case !exactIn:
		z.scale = sub(q124, tail)
	case !w.Gt(&y):
		z.scale = add(q124, tail)
	default:
		excess := shl(sub(w, y), 5)
		z.scale = add(q124, mulDiv(sub(mul(*big256.U3, w), excess), shl(r, 119), m))
	}
	return z
}

// Signed arithmetic shift rounds negative products toward minus infinity.
func mulQ124(a, b uint256.Int) uint256.Int {
	a.Mul(&a, &b)
	return *a.SRsh(&a, 124)
}

func (z *rateTerms) rate(inv *invariant, exactIn bool) uint256.Int {
	g, h := inv.g, inv.h
	d := sub(add(q124, offset), z.delta)
	var off, gradient uint256.Int
	if exactIn {
		off = sub(g, mulQ124(offset, h))
		gradient = h
	} else {
		off = sub(mulQ124(offset, g), h)
		gradient = g
	}
	off = add(off, z.eta)
	a := sub(mulQ124(gradient, z.k), z.e)
	b := add(mulQ124(gradient, z.scale), mulQ124(off, z.k))
	correction := shl(add(z.j, mulQ124(z.e, d)), 1)
	c := sub(mulQ124(off, z.scale), shl(mulQ124(z.j, add(q124, offset)), 1))
	c = sub(c, mulQ124(z.e, mulQ124(d, d)))
	if exactIn {
		b = add(b, add(z.muN, correction))
		c = add(c, sub(z.n, mulQ124(offset, z.muN)))
	} else {
		b = add(b, sub(z.n, correction))
		c = add(c, sub(mulQ124(offset, z.n), z.muN))
	}
	// Preserve all 248 fractional bits of the discriminant.
	disc := sub(mul(b, b), shl(mul(a, c), 2))
	disc.Sqrt(&disc)
	c.Abs(&c)
	return add(offset, div(shl(c, 125), add(b, disc)))
}
