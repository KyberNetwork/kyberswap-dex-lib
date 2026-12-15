// Ported from lunarbase-v2-math 0.1.0, Copyright (c) 2026 LunarBase.
// SPDX-License-Identifier: MIT

package lunarbasev2

type model struct {
	curve
	price, start, startRate, exactPPM, baseFee, flatAsk number
	markup, share, gap, shortfall                       number
	flatBuy, exact                                      bool
}

func prepare(s *Snapshot, base, output reserve, partner Partner, exempt, buy bool) model {
	principal, price, targetPPM := unsigned(s.PrincipalCash), unsigned(s.Oracle.Price), n(uint64(s.PrincipalTargetBps))
	check(principal != zero && !maxCash.lt(principal) && !maxBase.lt(base.available) && price != zero && price.v.BitLen() <= 112 && !ppm.lt(targetPPM))
	perPPM := principal.mul(wad.div(ppm))
	target, width := perPPM.mul(targetPPM), perPPM.mul(n(uint64(s.Curve.QMaxBps)))
	check(!maxBase.mul(price).lt(target.max(width)))
	m := model{curve: newCurve(s.Curve, width.md(atom, price)), price: price, gap: output.gap, shortfall: base.shortfall}
	if partner.Active {
		m.share = n(uint64(partner.SharePpm))
		m.markup = n(uint64(partner.MarkupPpm))
		check(m.share.v.BitLen() <= 24 && m.markup.v.BitLen() <= 24)
	}
	m.start = base.available.mul(atom).sub(target.md(atom, price))
	retreat := s.Oracle.BidRetreatPpm
	if buy {
		m.start = m.start.neg()
		retreat = s.Oracle.AskRetreatPpm
	}
	m.startRate = m.rate(m.start)
	m.baseFee = m.startRate.max(zero)
	m.exactPPM, m.exact = m.flatRate(m.start, m.start)
	shift := m.markup.add(n(uint64(retreat)))
	headroom := ppm.sub(m.high).sub(shift)
	check(zero.lt(headroom))
	if !exempt && s.FeeMultiplier.Gt(&one.v) && m.baseFee != zero {
		multiplier := unsigned(s.FeeMultiplier)
		extra := multiplier.sub(one)
		if m.exact {
			check(!headroom.sub(one).div(m.exactPPM).lt(extra))
			shift = shift.add(m.exactPPM.mul(extra))
			m.exactPPM = m.exactPPM.mul(multiplier)
			m.baseFee = m.exactPPM.asRate()
		} else {
			check(!headroom.asRate().sub(one).div(m.baseFee).lt(extra))
			m.surcharge = m.baseFee.mul(extra)
			m.baseFee = m.baseFee.add(m.surcharge)
		}
	}
	m.low, m.mid, m.high = m.low.add(shift), m.mid.add(shift), m.high.add(shift)
	adjust := m.surcharge.add(shift.asRate())
	m.eq.rate, m.imb.rate = m.eq.rate.add(adjust), m.imb.rate.add(adjust)
	if buy && m.exact {
		m.flatAsk = ppm.add(m.markup).add(n(uint64(retreat))).add(m.exactPPM)
		_, m.flatBuy = m.flatRate(m.start, m.start.add(base.available.mul(atom)))
	}
	return m
}

func (m *model) fees(buy bool, input, output number) (number, number) {
	basis, unit := output, one
	if !buy {
		basis, unit = input.mul(m.price), wad
	}
	rate, markup, scale := m.baseFee, m.markup.asRate(), q
	if m.exact {
		rate, markup, scale = m.exactPPM.max(zero), m.markup, ppm
	}
	denom := unit.mul(scale)
	var protocol number
	if zero.lt(m.startRate) {
		protocol = basis.md(rate, denom)
	}
	if markup == zero {
		return protocol, zero
	}
	total := basis.md(rate.add(markup), denom)
	return protocol, total.sub(protocol)
}
func (m *model) buyCost(out number) number {
	check(!maxBase.lt(out))
	if out == zero {
		return zero
	}
	if !m.flatBuy {
		value, flat := m.activeBuy(out.mul(atom), false)
		if !flat || m.flatAsk == zero {
			return value.up(m.price, valueDenom)
		}
	}
	return out.mul(m.price).up(m.flatAsk, wadPPM)
}
func (m *model) buyOutput(in number) number {
	if !m.flatBuy {
		estimate, flat := m.activeBuy(in.md(valueDenom, m.price), true)
		if !flat || m.flatAsk == zero {
			out := estimate.div(atom)
			if in.lt(m.buyCost(out)) {
				check(out != zero && !in.lt(m.buyCost(out.sub(one))))
				return out.sub(one)
			}
			if out == maxBase || in.lt(m.buyCost(out.add(one))) {
				return out
			}
			check(!out.add(one).lt(maxBase) || in.lt(m.buyCost(out.add(two))))
			return out.add(one)
		}
	}
	return in.mul(wad).md(ppm, m.price.mul(m.flatAsk))
}
func (m *model) sellOutput(in number) number {
	check(!maxBase.lt(in))
	if in == zero {
		return zero
	}
	distance, refill := in.mul(atom), in.min(m.shortfall).mul(atom)
	end, raw := m.start.add(distance).sub(refill), in.mul(m.price)
	if flat, ok := m.flatRate(m.start, end); ok {
		return raw.md(ppm.sub(flat), wadPPM)
	}
	spread := m.integral(m.start, end)
	if refill != zero {
		spread = spread.add(refill.mulQ(m.rate(m.start)))
	}
	out := distance.sub(spread).md(m.price, valueDenom)
	if m.startRate.lt(zero) {
		return out
	}
	protocol, partner := m.fees(false, in, zero)
	limit := raw.div(wad).sub(protocol).sub(partner)
	check(!limit.lt(zero))
	return out.min(limit)
}
func (m *model) finalizeSell(out, in number) number {
	if m.sellOutput(in).lt(out) {
		check(!m.sellOutput(in.add(one)).lt(out))
		return in.add(one)
	}
	if in == zero || m.sellOutput(in.sub(one)).lt(out) {
		return in
	}
	check(!one.lt(in) || m.sellOutput(in.sub(two)).lt(out))
	return in.sub(one)
}
func (m *model) sellCost(out number) number {
	if flat, ok := m.flatRate(m.start, m.start); ok {
		candidate := out.up(wadPPM, m.price.mul(ppm.sub(flat)))
		check(!maxBase.lt(candidate))
		movement := candidate.sub(m.shortfall).max(zero)
		if _, ok := m.flatRate(m.start, m.start.add(movement.mul(atom))); ok {
			return candidate
		}
	}
	value := out.up(valueDenom, m.price)
	refill := maxBase.min(m.shortfall)
	if refill != zero {
		rate := q.sub(m.rate(m.start))
		refillValue := refill.mul(atom).md(rate, q)
		if !refillValue.lt(value) {
			return m.finalizeSell(out, value.up(q, rate).up(one, atom))
		}
		value = value.sub(refillValue)
	}
	end := m.inverse(m.potential(m.start).add(value))
	return m.finalizeSell(out, refill.add(end.sub(m.start).max(zero).up(one, atom)))
}
