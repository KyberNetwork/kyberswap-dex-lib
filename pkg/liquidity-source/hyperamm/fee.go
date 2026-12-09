package hyperamm

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// feeGridFracs are fractions of the no-fee maximum input at which the tracker samples
// getSwapFeeInBips. The fee curve is flat near 0, climbs steeply through a state-dependent
// knee and caps at baseFeeBps + maxImbalancePenaltyBps, so the grid is dense (1/32 steps)
// across [1/4, 1] of the swappable range. The 5/4 tail covers inputs that still fill after
// the fee markup (maxIn × (10000 + fee) / 10000).
var feeGridFracs = [][2]uint64{
	{1, 64}, {1, 32}, {1, 16}, {1, 8}, {3, 16}, {1, 4},
	{9, 32}, {10, 32}, {11, 32}, {12, 32}, {13, 32}, {14, 32}, {15, 32},
	{16, 32}, {17, 32}, {18, 32}, {19, 32}, {20, 32}, {21, 32}, {22, 32},
	{23, 32}, {24, 32}, {25, 32}, {26, 32}, {27, 32}, {28, 32}, {29, 32},
	{30, 32}, {31, 32}, {1, 1}, {5, 4},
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
// Without a tracked curve it falls back to the amount-0 reference fee.
func (s *PoolSimulator) feeFor(indexIn int, amountIn *uint256.Int) uint64 {
	samples := s.FeeSamples[indexIn]
	if len(samples) == 0 {
		return s.RefFeeFrom[indexIn]
	}
	if !amountIn.Gt(samples[0].Amount) {
		return samples[0].FeeBps
	}
	last := samples[len(samples)-1]
	if !amountIn.Lt(last.Amount) {
		return last.FeeBps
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
	var dx, da uint256.Int
	dx.Sub(amountIn, a.Amount)
	da.Sub(b.Amount, a.Amount)
	if b.FeeBps >= a.FeeBps {
		var delta uint256.Int
		big256.MulDivUp(&delta, uint256.NewInt(b.FeeBps-a.FeeBps), &dx, &da)
		return a.FeeBps + delta.Uint64()
	}
	var delta uint256.Int
	big256.MulDivDown(&delta, uint256.NewInt(a.FeeBps-b.FeeBps), &dx, &da)
	return a.FeeBps - delta.Uint64()
}
