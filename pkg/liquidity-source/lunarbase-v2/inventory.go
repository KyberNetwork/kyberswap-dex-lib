// Ported from lunarbase-v2-math 0.1.0, Copyright (c) 2026 LunarBase.
// SPDX-License-Identifier: MIT

package lunarbasev2

import "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

type side struct{ rate, k, bend number }
type curve struct {
	eq, imb                           side
	length, low, mid, high, surcharge number
}

func newSide(start, delta, shape number) side {
	check(!shape.lt(n(100)) && !n(1_000_000_000).lt(shape))
	g := shape.asRate()
	return side{start.asRate(), g.sub(q), delta.asRate().md(g.md(g, g.add(q)), q)}
}

func newCurve(cfg CurveConfig, length number) curve {
	s, d := n(uint64(cfg.SMaxBps)), n(uint64(cfg.DMinBps))
	low, mid, high := s.sub(d), number{*big256.NewI(int64(cfg.DMaxBps))}, s.add(d)
	check(cfg.QMaxBps > 0 && cfg.QMaxBps <= 1000000 && length != zero && high.lt(ppm) && ppm.neg().lt(low) && !mid.lt(low) && !high.lt(mid))
	return curve{
		eq:     newSide(low, mid.sub(low), n(uint64(cfg.GEqPpm))),
		imb:    newSide(mid, high.sub(mid), n(uint64(cfg.GImbPpm))),
		length: length, low: low, mid: mid, high: high,
	}
}
func (c *curve) rate(x number) number {
	if x == zero {
		return c.imb.rate
	}
	if !c.length.neg().lt(x) {
		return c.low.asRate().add(c.surcharge)
	}
	if !x.lt(c.length) {
		return c.high.asRate().add(c.surcharge)
	}
	s := c.imb
	if x.lt(zero) {
		s = c.eq
		x = x.add(c.length)
	}
	u := x.md(q, c.length)
	ku := s.k.mulQ(u)
	denom := q.add(ku)
	return s.rate.add(s.bend.md(u, denom).md(q.add(denom), denom))
}
func (c *curve) flatRate(from, to number) (number, bool) {
	if c.surcharge != zero {
		return zero, false
	}
	switch {
	case c.low == c.high || !c.length.neg().lt(to):
		return c.low, true
	case !from.lt(c.length):
		return c.high, true
	case c.low == c.mid && !zero.lt(to):
		return c.low, true
	case c.mid == c.high && !from.lt(zero), from == zero && to == zero:
		return c.mid, true
	}
	return zero, false
}

// Direct definite integral. Subtracting two rounded primitives instead
// loses precision for a small trade near a curve join.
func (s side) difference(u, w number) number {
	if u == w {
		return zero
	}
	du, dw := q.add(s.k.mulQ(u)), q.add(s.k.mulQ(w))
	numerator := u.add(w).add(s.k.mulQ(u.md(w, q)))
	contribution := s.bend.mulQ(numerator).divQ(du).divQ(dw)
	return w.sub(u).mulQ(s.rate.add(contribution))
}
func (c *curve) integral(from, to number) number {
	check(!to.lt(from))
	length := c.length
	var total number
	if from.lt(length.neg()) {
		end := to.min(length.neg())
		total = end.sub(from).mulQ(c.low.asRate().add(c.surcharge))
		from = end
	}
	if from.lt(zero) && from.lt(to) {
		end := to.min(zero)
		u, w := from.add(length).md(q, length), end.add(length).md(q, length)
		total = total.add(length.mulQ(c.eq.difference(u, w)))
		from = end
	}
	if from.lt(length) && from.lt(to) {
		end := to.min(length)
		total = total.add(length.mulQ(c.imb.difference(from.md(q, length), end.md(q, length))))
		from = end
	}
	if from.lt(to) {
		total = total.add(to.sub(from).mulQ(c.high.asRate().add(c.surcharge)))
	}
	return total
}

// The bid potential uses a linear coefficient of one and spread -1.
func (c *curve) potential(x number) number {
	if x == zero {
		return zero
	}
	length := c.length
	if x.lt(zero) {
		u := length.add(x).max(zero).md(q, length)
		primitive := length.mulQ(c.eq.difference(u, q)).neg()
		if x.lt(length.neg()) {
			primitive = primitive.add(x.add(length).mulQ(c.low.asRate().add(c.surcharge)))
		}
		return x.sub(primitive)
	}
	u := x.min(length).md(q, length)
	s := c.imb
	factor := s.rate.mulQ(u).add(s.bend.md(u, q).md(u, q.add(s.k.mulQ(u))))
	primitive := length.mulQ(factor)
	if length.lt(x) {
		primitive = primitive.add(x.sub(length).mulQ(c.high.asRate().add(c.surcharge)))
	}
	return x.sub(primitive)
}
func (c *curve) inverse(y number) number {
	if y == zero {
		return zero
	}
	left := y.lt(zero)
	bound, lim, s := c.length, c.high, c.imb
	if left {
		bound, lim, s = bound.neg(), c.low, c.eq
	}
	join := c.potential(bound)
	if (left && !join.lt(y)) || (!left && !y.lt(join)) {
		terminal := lim.asRate().add(c.surcharge)
		return bound.add(y.sub(join).divQ(q.sub(terminal)))
	}
	if left {
		y = y.sub(join)
	}
	y = y.md(q, c.length)
	slope := q.sub(s.rate)
	var u number
	if s.bend == zero {
		u = y.md(q, slope)
	} else {
		b := slope.sub(s.k.mulQ(y))
		coeff := slope.mulQ(s.k).sub(s.bend)
		disc := b.mulQ(b).add(n(4).mul(coeff.mulQ(y)))
		denom := b.add(disc.sqrtQ())
		check(zero.lt(denom))
		u = y.mul(two).divQ(denom)
	}
	check(!q.add(q.div(number{*big256.TenPow(32)})).lt(u))
	position := c.length.md(u.min(q), q)
	if left {
		return position.sub(c.length)
	}
	return position
}
