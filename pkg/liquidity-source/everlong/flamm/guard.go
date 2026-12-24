package everlongflamm

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// A venue that holds a minimum position (CAP_HELD_REPAY, Lista Moolah's) is passed over by the Router's plan where a
// draw would leave its debt under that minimum, or within releaseSlack units over it while it owes, and the pool's
// quote then refuses (FLAMMPairQuoteLib). With F what the pool frees of the output before a draw (its held, supplied
// and posted output), a payout past custody and under E = F + minimum - owed (plus releaseSlack where it owes) can
// refuse, while a payout within custody, or at or over E, passes the minimum. Neither a chord nor a flat span knows
// where that window falls between two probed sizes, so a direction whose output such a venue lends keeps one piece of
// its ladder: the sizes paid from custody, or those paying at least E (keepHeld).
const (
	// capHeldRepay is the capabilities() bit of a venue's account that holds a minimum position
	// (IFinancingAccount.CAP_HELD_REPAY): its minimum is IHeldRepay.minimumDebt.
	capHeldRepay = 512
	// releaseSlack is how far over its minimum an owing venue's debt must stay (MMRouterLib.RELEASE_SLACK).
	releaseSlack = 4
)

var (
	// minPartsBandWad is the least band the protocol's part is bounded by (FLAMMStore.MIN_FEE_BAND_WAD, 1 %).
	minPartsBandWad = uint256.NewInt(1e16)
	e19             = big256.TenPow(19)
)

// heldRepay is what a refresh read of the live venue holding a minimum position that lends a token: its minimum
// (minimumDebt), nil where that read failed or answered not ok, as the venue then lends nothing; and whether it is the
// only live venue lending the token.
type heldRepay struct {
	floor *uint256.Int
	sole  bool
}

// withMargin is a minimum with the margin a fill landing after the read needs, as the venue's minimum moves with its
// oracle: 1 % over, rounded up. It saturates at the largest uint256.
func withMargin(floor *uint256.Int) *uint256.Int {
	m := new(uint256.Int).Div(floor, big256.U100)
	if !new(uint256.Int).Mod(floor, big256.U100).IsZero() {
		m.AddUint64(m, 1)
	}
	if _, over := m.AddOverflow(m, floor); over {
		m.SetAllOne()
	}
	return m
}

// heldParts bounds what the protocol's part and the operator's share add to a payout of y labelled f in a band of
// `band`: the larger of the label's fee, the band's bound at the highest spread rate (three tenths of the band, at
// least 1 %) and the notional floor (a thousandth of y), each rounded up, plus one. False where the label is no fee,
// or a part is past 256 bits and so past any custody.
func heldParts(y, f, band *uint256.Int) (*uint256.Int, bool) {
	if !f.Lt(wad) {
		return nil, false
	}
	fee, okFee := mulDivCeil(y, f, new(uint256.Int).Sub(wad, f))
	b := band
	if b.Lt(minPartsBandWad) {
		b = minPartsBandWad
	}
	y3, over := new(uint256.Int).MulOverflow(y, big256.U3)
	bound, okBound := mulDivCeil(y3, b, e19)
	if !okFee || over || !okBound {
		return nil, false
	}
	parts := big256.Max(fee, bound)
	floor, _ := mulDivCeil(y, one, big256.U1000)
	parts = big256.Max(parts, floor)
	_, over = parts.AddOverflow(parts, one)
	return parts, !over
}

// keepHeld is the range of a settled ladder's points (x, y: the pool's outputs, each at most what it paid there) that
// a direction whose output g's venue lends may publish: all of them, none, or one piece. legs are the pool's
// positions as its request read them at the refresh block, the direction's input first, nil where no read of it
// answered (its band word zero), and band that read's band word; probes give each point's label (the largest fee
// priced or clipped at or under its input) and the pool's own answer at its input.
//
// Where the legs did not read nothing is published. The low piece is the points whose
// payout and parts fit the output's custody, with the spans between them; the high piece runs from the first point
// paying at least E, with nothing quoted under it. Where the minimum did not read, or another live venue lends the
// output too, the low piece alone is kept, as a draw split between venues can leave the minimum's slice under it.
// Where E is not past F every draw passes the minimum, and the ladder stands. Otherwise the piece whose top pays more
// is kept: the high one where it has a point, as every point of it pays past custody.
func keepHeld(x, y []*uint256.Int, probes []sampled, legs *[8]*uint256.Int, band *uint256.Int, g heldRepay) (lo, hi int) {
	if legs == nil {
		return 0, 0
	}
	held := legs[4]
	freed, over0 := new(uint256.Int).AddOverflow(held, legs[5])
	freed, over1 := freed.AddOverflow(freed, legs[6])
	low := 0
	for k := range y {
		label, paid := new(uint256.Int), y[k]
		for _, p := range probes {
			if p.used == nil || p.used.Gt(x[k]) {
				continue
			}
			if (p.status == statusPriced || p.status == statusClipped) && p.fee != nil && p.fee.Gt(label) {
				label = p.fee
			}
			if p.used.Eq(x[k]) && p.out != nil && p.out.Gt(paid) {
				paid = p.out
			}
		}
		parts, ok := heldParts(paid, label, band)
		if !ok {
			break
		}
		if _, over := parts.AddOverflow(parts, paid); over || parts.Gt(held) {
			break
		}
		low++
	}
	if g.floor == nil || !g.sole || low == len(y) {
		return 0, low
	}
	// the edge is freed + margin - owed: every draw passes the minimum where that is not past freed
	owed := legs[7]
	margin := withMargin(g.floor)
	if !owed.IsZero() {
		if _, over := margin.AddOverflow(margin, uint256.NewInt(releaseSlack)); over {
			margin.SetAllOne()
		}
	}
	if !owed.Lt(margin) {
		return 0, len(y)
	}
	edge, over2 := new(uint256.Int).AddOverflow(freed, margin.Sub(margin, owed))
	if over0 || over1 || over2 {
		return 0, low
	}
	for k := range y {
		if !y[k].Lt(edge) {
			return k, len(y)
		}
	}
	return 0, low
}

// cutHeld keeps points [lo, hi) of a settled ladder: a high piece's first point quotes nothing under it, and a ladder
// cut under its top no longer ends at the pool's input ceiling.
func cutHeld(s settled, lo, hi int) settled {
	if lo == 0 && hi == len(s.x) {
		return s
	}
	out := settled{x: s.x[lo:hi], y: s.y[lo:hi], flat: append([]bool(nil), s.flat[lo:hi]...),
		capped: s.capped && hi == len(s.x)}
	if len(s.f) == len(s.x) {
		out.f = s.f[lo:hi]
	}
	if len(out.flat) != 0 {
		out.flat[0] = false
	}
	return out
}
