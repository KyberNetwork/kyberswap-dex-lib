//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// The part of UniPoolPairGetters the swap's preamble reaches: a side's interest parameters and its multiplier previewed over an elapsed time. The
// views a swap never calls are not ported. No `unchecked` block: every operator is checked.

// getInterestParams is the side's interest model as storage holds it.
//
// port of UniPoolPairGetters._getInterestParams.
func (x *call) getInterestParams(side uint8) (params interestParams) {
	t := &x.s.Token[side]
	params.ProtocolInterestFeePips = t.ProtocolInterestFeePips
	params.OptimalPointBps = uint32(t.OptimalPointBps)
	params.InterestRateBaseBps = t.InterestRateBaseBps
	params.InterestRateOptimalBps = t.InterestRateOptimalBps
	params.InterestRateAddBps = t.InterestRateAddBps
	return params
}

// previewInterestMultiplierElapsed is the side's interest multiplier after elapsed seconds with no action: RAY
// without debt, the stored one at elapsed 0, MAX_INTEREST_MULTIPLIER once saturated, else compounded at the side's
// utilization rate (gross borrowed over the side cap rounded down).
//
// port of UniPoolPairGetters._previewInterestMultiplierElapsed.
func (x *call) previewInterestMultiplierElapsed(side uint8, elapsed *uint256.Int) uint256.Int {
	t := &x.s.Token[side]
	totalBorrowed := t.TotalBorrowed
	if totalBorrowed.IsZero() {
		return *fp.RAY
	}
	interestMultiplier := t.InterestMultiplier
	if elapsed.IsZero() {
		return interestMultiplier
	}
	if !interestMultiplier.Lt(&maxInterestMultiplier) {
		return maxInterestMultiplier
	}
	params := x.getInterestParams(side)
	// uint256(totalBorrowed) + Availability._posFront(token)
	front := x.posFront(side)
	grossBorrowed := fp.Add(&totalBorrowed, &front)
	maxBorrowable := x.sideCap(side, false)
	return calcInterestMultiplier(elapsed, &totalBorrowed, &grossBorrowed, &maxBorrowable, &params, &interestMultiplier)
}
