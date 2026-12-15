// Ported from lunarbase-v2-math 0.1.0, Copyright (c) 2026 LunarBase.
// SPDX-License-Identifier: MIT

package lunarbasev2

import "github.com/holiman/uint256"

type CurveConfig struct {
	GEqPpm  uint32 `json:"gEqPpm,string"`
	GImbPpm uint32 `json:"gImbPpm,string"`
	QMaxBps uint32 `json:"qMaxBps,string"`
	SMaxBps uint32 `json:"sMaxBps,string"`
	DMinBps uint32 `json:"dMinBps,string"`
	DMaxBps int32  `json:"dMaxBps,string"`
}
type Oracle struct {
	Price             uint256.Int
	ValidThroughBlock uint64 `json:"validThroughBlock,string"`
	BidRetreatPpm     uint32 `json:"bidRetreatPpm,string"`
	AskRetreatPpm     uint32 `json:"askRetreatPpm,string"`
}
type LPState struct {
	ClaimLiability, ClaimLiabilityRemainder, WeightedYieldRateBps uint256.Int
	LastAccruedAt                                                 uint64 `json:"lastAccruedAt,string"`
}
type Asset struct {
	Balance, TreasuryFees, PartnerFees, EscrowedAssets uint256.Int
	LP                                                 LPState
}
type Partner struct {
	Active         bool
	SharePpm       uint32 `json:"sharePpm,string"`
	MarkupPpm      uint32 `json:"markupPpm,string"`
	Remainder      uint32 `json:"remainder,string"`
	CumulativeFees uint256.Int
}
type Snapshot struct {
	Curve                    CurveConfig
	Oracle                   Oracle
	PrincipalCash            uint256.Int
	PrincipalTargetBps       uint32 `json:"principalTargetBps,string"`
	Cash, Base               Asset
	CashPartner, BasePartner Partner
	LanePaused, CorePaused   bool
	FeeMultiplier            uint256.Int
}
type fill struct {
	In, Out, Treasury, Partner, Remainder uint256.Int
	Next                                  Snapshot
}
type reserve struct{ available, gap, shortfall number }

func (a *Asset) reserve(ts uint64) reserve {
	clean := unsigned(a.Balance).sub(unsigned(a.PartnerFees)).sub(unsigned(a.EscrowedAssets))
	check(!clean.lt(zero))
	accrued := unsigned(a.LP.ClaimLiability)
	if last := a.LP.LastAccruedAt; last != 0 && last != ts {
		check(ts >= last)
		yield := unsigned(a.LP.WeightedYieldRateBps).mul(n(ts - last)).add(unsigned(a.LP.ClaimLiabilityRemainder))
		accrued = accrued.add(yield.div(n(31_536_000_000_000)))
	}
	protected := accrued.min(unsigned(a.TreasuryFees))
	available := clean.sub(protected).max(zero)
	check(!maxCash.lt(available))
	return reserve{available, accrued.sub(protected), protected.sub(clean).max(zero)}
}

func simulate(s Snapshot, ts, block uint64, exempt, buy, exactIn bool, amount uint256.Int) (result fill, err error) {
	defer catchDomain(&err)
	if s.CorePaused || s.LanePaused || s.Oracle.Price.IsZero() || s.Oracle.ValidThroughBlock == 0 || block > s.Oracle.ValidThroughBlock || amount.IsZero() || amount.BitLen() > 128 {
		return result, errUnavailable
	}
	base, cash := s.Base.reserve(ts), s.Cash.reserve(ts)
	input, output, partner := &s.Base, &s.Cash, &s.CashPartner
	room, available := maxBase.sub(base.available), cash
	if buy {
		input, output, partner = &s.Cash, &s.Base, &s.BasePartner
		room, available = maxCash.sub(cash.available), base
	}
	m := prepare(&s, base, available, *partner, exempt, buy)
	in, out := unsigned(amount), unsigned(amount)
	if exactIn {
		check(!room.lt(in) && available.available != zero)
		if buy {
			check(!two.mul(maxBase.add(two.mul(maxCash))).up(m.price, wad).lt(in))
			out = m.buyOutput(in)
		} else {
			out = m.sellOutput(in)
		}
	} else {
		check(!available.available.lt(out))
		if buy {
			in = m.buyCost(out)
		} else {
			in = m.sellCost(out)
		}
		check(!room.lt(in))
	}
	check(zero.lt(in) && zero.lt(out))
	protocol, markup := m.fees(buy, in, out)
	share, rem := zero, n(uint64(partner.Remainder))
	if partner.Active {
		numerator := protocol.mul(m.share).add(rem)
		share = numerator.div(ppm)
		rem = numerator.sub(share.mul(ppm))
	}
	treasury, fee := protocol.sub(share), share.add(markup)
	check(!treasury.lt(zero) && !available.available.lt(out.add(fee).add(treasury.min(m.gap))))
	input.Balance = unsigned(input.Balance).add(in).v
	output.Balance = unsigned(output.Balance).sub(out).v
	output.TreasuryFees = unsigned(output.TreasuryFees).add(treasury).v
	if partner.Active {
		partner.Remainder = uint32(rem.v.Uint64())
		output.PartnerFees = unsigned(output.PartnerFees).add(fee).v
		partner.CumulativeFees = unsigned(partner.CumulativeFees).add(fee).v
	}
	check(output.TreasuryFees.BitLen() <= 128 && output.PartnerFees.BitLen() <= 128 && partner.CumulativeFees.BitLen() <= 128)
	input.reserve(ts)
	output.reserve(ts)
	return fill{in.v, out.v, treasury.v, fee.v, rem.v, s}, nil
}
