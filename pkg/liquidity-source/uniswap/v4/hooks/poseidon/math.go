package poseidon

import (
	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Config mirrors PoseidonHook.Config.
type Config struct {
	Asset        uint32 `json:"a"`
	BaseIs0      bool   `json:"b0"`
	Dec0         uint8  `json:"d0"`
	Dec1         uint8  `json:"d1"`
	BaseFee      uint32 `json:"bf"` // pips
	MaxFee       uint32 `json:"mf"` // pips
	CalmBps      uint16 `json:"cm"`
	Slope        uint16 `json:"sl"`
	DepthBps     uint16 `json:"db"`
	ImbalanceBps uint16 `json:"ib"`
	SampleSecs   uint32 `json:"ss"`
	CaptureBps   uint16 `json:"cp"`
}

// Sample mirrors PoseidonHook.Sample, the two speed samples.
type Sample struct {
	PrevMark uint64 `json:"pm"`
	PrevAt   uint64 `json:"pa"`
	CurMark  uint64 `json:"cm"`
	CurAt    uint64 `json:"ca"`
}

// Signals are the feed reads beforeSwap makes, as of the tracked block. Mark 0 is a failed markPx read
// (or a 0 / >uint64 answer): the hook then skips both signals and charges the base fee.
type Signals struct {
	Mark    uint64 `json:"m"`
	DepthOK bool   `json:"dk"`
	Bid     uint64 `json:"bd"`
	Ask     uint64 `json:"ak"`
}

// poolPx is PoseidonHook.poolPx: the pool's price of the HyperCore asset in USD, 1e8, capped at
// uint64. ok is false where the contract reverts (an overflow or a zero denominator), which drops the
// gap term (the hook calls it in a try).
func poolPx(sqrtP *uint256.Int, c *Config) (px uint64, ok bool) {
	if sqrtP.IsZero() {
		return 0, true
	}
	var pX128, num, den, res uint256.Int
	pX128.MulDivOverflow(sqrtP, sqrtP, u2Pow64) // sqrtP < 2^160, so the quotient fits
	var overflow bool
	if c.BaseIs0 {
		// mulDiv(pX128, 10^dec0 * 1e8, 10^dec1 << 128); dec <= 24, so both constants fit
		num.Mul(big256.TenPow(c.Dec0), uPxScale)
		den.Lsh(big256.TenPow(c.Dec1), 128)
		_, overflow = res.MulDivOverflow(&pX128, &num, &den)
	} else {
		// mulDiv(10^dec1 * 1e8, 2^128, pX128 * 10^dec0), the product checked
		if _, overflow = den.MulOverflow(&pX128, big256.TenPow(c.Dec0)); overflow || den.IsZero() {
			return 0, false
		}
		num.Mul(big256.TenPow(c.Dec1), uPxScale)
		_, overflow = res.MulDivOverflow(&num, u2Pow128, &den)
	}
	if overflow {
		return 0, false
	}
	if res.Gt(uMaxU64) {
		return ^uint64(0), true
	}
	return res.Uint64(), true
}

// relBps is (a - b) * 10_000 / b, truncated toward zero like Solidity's int256 division. b > 0.
func relBps(a, b uint64) int256.Int {
	var x, y, r int256.Int
	x.SetUint64(a)
	y.SetUint64(b)
	r.Sub(&x, &y)
	r.Mul(&r, x.SetUint64(bps))
	r.Quo(&r, &y)
	return r
}

// combine is PoseidonHook._combine at sqrt price sqrtP and time now, for a successful mark read.
func combine(c *Config, sig *Signals, s *Sample, sqrtP *uint256.Int, now uint64) (gap, storm int256.Int) {
	if pp, ok := poolPx(sqrtP, c); ok && pp > 0 {
		gap = relBps(sig.Mark, pp)
	}

	// storm 1: book imbalance
	if sig.DepthOK {
		if sig.Bid != 0 || sig.Ask != 0 {
			var bid, ask, totI int256.Int
			bid.SetUint64(sig.Bid)
			ask.SetUint64(sig.Ask)
			totI.Add(&bid, &ask) // < 2^65
			bid.Sub(&bid, &ask)
			bid.Mul(&bid, ask.SetUint64(uint64(c.ImbalanceBps)))
			bid.Quo(&bid, &totI)
			storm.Add(&storm, &bid)
		}
	}

	// storm 2: speed vs a sample at least one window old (and at most three)
	w := uint64(c.SampleSecs)
	refMark, refAt := s.PrevMark, s.PrevAt
	if s.CurAt != 0 && now >= s.CurAt+w {
		refMark, refAt = s.CurMark, s.CurAt
	}
	if refAt != 0 && refMark != 0 && now <= refAt+3*w {
		sp := relBps(sig.Mark, refMark)
		if sp.Sign() > 0 && gap.Sign() > 0 {
			if sp.Gt(&gap) {
				sp.Sub(&sp, &gap)
			} else {
				sp.Clear()
			}
		} else if sp.Sign() < 0 && gap.Sign() < 0 {
			if sp.Lt(&gap) {
				sp.Sub(&sp, &gap)
			} else {
				sp.Clear()
			}
		}
		storm.Add(&storm, &sp)
	}
	return gap, storm
}

// abs returns |x| as a uint256; x > int256 min.
func abs(x *int256.Int) uint256.Int {
	var a int256.Int
	if x.Sign() < 0 {
		a.Neg(x)
	} else {
		a.Set(x)
	}
	return uint256.Int(a)
}

// feeFor is PoseidonHook.feeFor: base + max(arbitrage part, storm part), capped at maxFee, in pips.
func feeFor(c *Config, gap, storm *int256.Int, sellsBase bool) uint32 {
	var arb, st, t uint256.Int
	g := abs(gap)
	baseBps := uint64(c.BaseFee / 100)
	// gap > 0: pool cheaper than the mark, buying closes it; gap < 0: selling closes it
	if g.GtUint64(baseBps) && g.GtUint64(uint64(c.CalmBps)) &&
		((gap.Sign() > 0 && !sellsBase) || (gap.Sign() < 0 && sellsBase)) {
		// (g - baseBps) * 100 * captureBps / 10_000; |gap| < 2^78, so the product fits
		arb.Sub(&g, t.SetUint64(baseBps))
		arb.Mul(&arb, t.SetUint64(100*uint64(c.CaptureBps)))
		arb.Div(&arb, t.SetUint64(bps))
	}
	s := abs(storm)
	if s.GtUint64(uint64(c.CalmBps)) && ((storm.Sign() < 0 && sellsBase) || (storm.Sign() > 0 && !sellsBase)) {
		st.Sub(&s, t.SetUint64(uint64(c.CalmBps)))
		st.Mul(&st, t.SetUint64(uint64(c.Slope))) // |storm| < 2^80, so the product fits
	}
	if st.Gt(&arb) {
		arb = st
	}
	if arb.GtUint64(uint64(c.MaxFee)) { // f > maxFee whatever the base
		return c.MaxFee
	}
	return min(c.BaseFee+uint32(arb.Uint64()), c.MaxFee)
}

// quoteFee is what beforeSwap charges: the fee, and the cut of it (pips) Troy takes in afterSwap. The
// LP fee the pool swaps with is fee - cut.
func quoteFee(c *Config, sig *Signals, s *Sample, cutBps uint16, hasTreasury bool, sqrtP *uint256.Int,
	now uint64, sellsBase bool) (fee, cut uint32) {
	var gap, storm int256.Int
	if sig.Mark != 0 {
		gap, storm = combine(c, sig, s, sqrtP, now)
	}
	fee = feeFor(c, &gap, &storm, sellsBase)
	// fee >= baseFee: feeFor never returns less, and the config guarantees baseFee <= maxFee
	cut = uint32(uint64(fee-c.BaseFee) * uint64(cutBps) / bps)
	if !hasTreasury {
		cut = 0
	}
	return fee, cut
}

// roll is the sample update _signals makes in beforeSwap after a successful mark read.
func roll(c *Config, s *Sample, mark, now uint64) {
	if s.CurAt == 0 || now >= s.CurAt+uint64(c.SampleSecs) {
		*s = Sample{PrevMark: s.CurMark, PrevAt: s.CurAt, CurMark: mark, CurAt: now}
	}
}
