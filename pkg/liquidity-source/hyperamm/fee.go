package hyperamm

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// feeGridFracs are fractions of the no-fee maximum input at which the tracker samples
// getSwapFeeInBips. The fee curve is flat near 0, climbs steeply through a state-dependent
// knee and caps at baseFeeBps + maxImbalancePenaltyBps, so the grid is dense (1/32 steps)
// across [1/4, 1] of the swappable range. The 33/32 tail sits just past the largest input
// that can fill (maxIn × (10000 + fee) / 10000 ≈ 1.02 × maxIn at the 206 cap), so the last
// segment is short and its chord cannot under-fee a cap reached between 1.0 and 1.25.
var feeGridFracs = [][2]uint64{
	{1, 64}, {1, 32}, {1, 16}, {1, 8}, {3, 16}, {1, 4},
	{9, 32}, {10, 32}, {11, 32}, {12, 32}, {13, 32}, {14, 32}, {15, 32},
	{16, 32}, {17, 32}, {18, 32}, {19, 32}, {20, 32}, {21, 32}, {22, 32},
	{23, 32}, {24, 32}, {25, 32}, {26, 32}, {27, 32}, {28, 32}, {29, 32},
	{30, 32}, {31, 32}, {1, 1}, {33, 32},
}

// feeGridAmounts returns the strictly increasing, non-zero sample amounts for one
// direction: feeGridFracs × maxIn, deduplicated after flooring (a small maxIn collapses
// neighbouring fractions onto the same wei amount).
func feeGridAmounts(maxIn *uint256.Int) []*uint256.Int {
	amounts := make([]*uint256.Int, 0, len(feeGridFracs))
	var prev uint256.Int
	for _, f := range feeGridFracs {
		amt := big256.MulDivDown(new(uint256.Int), maxIn, uint256.NewInt(f[0]), uint256.NewInt(f[1]))
		if amt.IsZero() || amt.Eq(&prev) {
			continue
		}
		amounts = append(amounts, amt)
		prev.Set(amt)
	}
	return amounts
}

// feeFor returns the fee in bps for amountIn from the tracked fee curve, linearly
// interpolated between samples and rounded UP so rounding never under-fees (over-quotes).
// On a rising segment whose upper point is on the plateau (the next sample has the same
// fee) it charges the upper fee: the curve is concave where it enters its cap, so the
// chord under-fees there; so does the last rising segment of a cut curve. The last
// sample of an uncut curve (the 33/32 tail, past the largest fill) is NOT assumed to be
// on the plateau: the curve may still be climbing there (chain-exact fee 40 inside the
// last segment at executor block 53422720). Falling segments charge the higher left fee.
// A missing curve, or an amount past the last surviving sample of a cut curve,
// refuses the quote.
func (s *PoolSimulator) feeFor(indexIn int, amountIn *uint256.Int) (uint64, error) {
	samples := s.FeeSamples[indexIn]
	if len(samples) == 0 {
		return 0, ErrFeeCurveIncomplete
	}
	// Same-direction swaps within a block pay fee(cumulative gross input + amount)
	// on the pristine curve (chain capture, block 53434223, testdata/reuse.json).
	if c := s.consumed[indexIn]; c != nil {
		amountIn = new(uint256.Int).Add(amountIn, c)
	}
	// A cut curve ends at its last surviving sample: everything above it is
	// unknown (the next sample failed), including the gap below the cut amount.
	// Clamping there would under-fee a rising curve, so refuse instead. With only
	// the amount-0 point left this refuses every non-zero quote.
	if s.FeeCutFrom[indexIn] != nil && amountIn.Gt(samples[len(samples)-1].Amount) {
		return 0, ErrFeeCurveIncomplete
	}
	if !amountIn.Gt(samples[0].Amount) {
		return samples[0].FeeBps, nil
	}
	last := samples[len(samples)-1]
	if !amountIn.Lt(last.Amount) {
		return last.FeeBps, nil
	}

	lo, hi := 0, len(samples)-1
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		if !samples[mid].Amount.Gt(amountIn) {
			lo = mid
		} else {
			hi = mid
		}
	}
	a, b := samples[lo], samples[hi]
	// An amount exactly on a sample pays that sample's fee; the segment rules
	// below apply only strictly inside the segment.
	if amountIn.Eq(a.Amount) {
		return a.FeeBps, nil
	}
	if b.FeeBps > a.FeeBps && hi+1 < len(samples) && samples[hi+1].FeeBps == b.FeeBps {
		return b.FeeBps, nil
	}
	// On a cut curve the sample after b is unknown, so b may be where the curve enters
	// its cap (concave, the chord under-fees): charge the upper fee on that last segment.
	if b.FeeBps > a.FeeBps && hi == len(samples)-1 && s.FeeCutFrom[indexIn] != nil {
		return b.FeeBps, nil
	}
	if b.FeeBps >= a.FeeBps {
		var dx, da, delta uint256.Int
		dx.Sub(amountIn, a.Amount)
		da.Sub(b.Amount, a.Amount)
		big256.MulDivUp(&delta, uint256.NewInt(b.FeeBps-a.FeeBps), &dx, &da)
		fee := a.FeeBps + delta.Uint64()
		// The chain fee moves in 2-bps steps (every sampled fee is even), so an
		// odd chord value under-fees: round up to the next even fee, capped at
		// the upper sample's fee.
		if fee%2 == 1 && fee < b.FeeBps {
			fee++
		}
		return fee, nil
	}
	return a.FeeBps, nil
}
