// Ported from lunarbase-v2-math 0.1.0, Copyright (c) 2026 LunarBase.
// SPDX-License-Identifier: MIT

package lunarbasev2

type section struct{ width, ask, meanAsk, weight number }

func (c *curve) section(start number) section {
	ask := q.add(c.rate(start))
	s := section{ask: ask, meanAsk: ask}
	if !start.lt(c.length) || c.low == c.high || (!start.lt(zero) && c.mid == c.high) {
		return s
	}
	if start.lt(c.length.neg()) {
		s.width = c.length.neg().sub(start)
		return s
	}
	side := c.imb
	s.width = c.length.sub(start)
	if start.lt(zero) {
		side = c.eq
		s.width = start.neg()
	}
	if side.bend == zero {
		return s
	}
	remaining := s.width.md(q, c.length)
	g := q.add(side.k)
	origin := g.sub(side.k.mulQ(remaining))
	s.weight = g.md(q, origin)
	change := side.bend.md(remaining, origin).md(q, origin)
	s.meanAsk = ask.add(change.md(q, g))
	return s
}

func (s section) mean(z number) number {
	weighted := s.weight.md(z, q)
	return s.ask.add(s.meanAsk.sub(s.ask).md(weighted, q.sub(z).add(weighted)))
}

// Solve the segment quadratic after rescaling its coefficients. Rounding at
// each step matches the on-chain inverse, including around an APR boundary.
func (s section) fraction(amount, n0, n1, d number) number {
	scale := s.width.max(amount)
	c := amount.md(d, scale)
	a := s.weight.md(s.width.md(n1, scale).sub(c).max(zero), q)
	b := s.width.md(n0, scale).sub(c).sub(s.weight.md(c, q))
	scale = a.max(c).max(b.abs())
	if scale == zero {
		return zero
	}
	a, c = a.md(q, scale), c.md(q, scale)
	absB := b.abs().md(q, scale)
	root := absB.md(absB, q).add(n(4).mul(a.md(c, q))).sqrtQ()
	num, rest := two.mul(c), root.add(absB)
	if b.lt(zero) {
		num, rest = rest, two.mul(a)
	}
	return num.md(q, num.add(rest))
}

func convert(ask, amount number, exactIn bool) number {
	if exactIn {
		return amount.md(q, ask)
	}
	return amount.md(ask, q)
}

func (m *model) activeBuy(remaining number, exactIn bool) (number, bool) {
	start, gap, other, flat := m.start, m.gap.min(maxCash).mul(atom), zero, true
	if remaining == zero {
		return other, flat
	}
	treasury := q.sub(m.share.asRate()).md(m.baseFee, q)
	// At most four curve sections and one additional APR funding boundary.
	for range 5 {
		s := m.section(start)
		if s.width == zero {
			return other.add(convert(s.ask, remaining, exactIn)), flat
		}
		flat = flat && s.weight == zero
		divisor := q.add(m.markup.asRate()).add(m.baseFee)
		distance, limit := s.width, s.meanAsk
		if gap == zero {
			divisor = divisor.sub(treasury)
		} else {
			fill := distance.md(treasury, divisor)
			if gap.lt(fill) {
				if s.ask == s.meanAsk {
					distance = gap.md(divisor, treasury)
				} else {
					z := s.fraction(gap, treasury, treasury, divisor)
					distance = s.width.md(z, q)
					limit = s.mean(z)
				}
			}
			gap = gap.sub(fill).max(zero)
		}
		cost, value := limit, q
		if !exactIn {
			cost, value = value, cost
		}
		spent := distance.md(cost, divisor)
		if !spent.lt(remaining) {
			if remaining.lt(spent) && s.ask != s.meanAsk {
				first, last := s.ask, s.meanAsk
				if !exactIn {
					first, last = q, q
				}
				limit = s.mean(s.fraction(remaining, first, last, divisor))
			}
			return other.add(convert(limit, remaining, exactIn)), flat
		}
		remaining = remaining.sub(spent)
		other = other.add(distance.md(value, divisor))
		start = start.add(distance)
	}
	panic(errDomain)
}
