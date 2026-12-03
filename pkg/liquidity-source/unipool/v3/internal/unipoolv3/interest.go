//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// The pure interest math of UniPoolPairState: the utilization rate and the
// compounding of a side's borrow multiplier. On the swap path, State.updateState
// calls UniPoolPairGetters._previewInterestMultiplierElapsed, the only caller of calcInterestMultiplier, which calls calcInterestRate; the rate's other caller,
// UniPoolPairGetters, is a view.

// interestParams is UniPoolTypes.InterestParams: a token side's interest model, as
// UniPoolPairGetters._getInterestParams copies it from storage.
type interestParams struct {
	ProtocolInterestFeePips uint32 // uint24
	OptimalPointBps         uint32 // uint16
	InterestRateBaseBps     uint32
	InterestRateOptimalBps  uint32
	InterestRateAddBps      uint32
}

// The constants of UniPoolPairState. Read only: never the receiver of a uint256 operation.
var (
	// maxInterestRateRay is MAX_INTEREST_RATE_RAY = UniPoolFactoryConstants.MAX_INTEREST_RATE_BPS · BPS_TO_RAY =
	// 100 000 · 1e23 = 1e28.
	maxInterestRateRay = *uint256.MustFromDecimal("10000000000000000000000000000")
	// maxInterestMultiplier is MAX_INTEREST_MULTIPLIER = RAY · RAY = 1e54.
	maxInterestMultiplier = *uint256.MustFromDecimal("1000000000000000000000000000000000000000000000000000000")
	// secondsPerYear is the literal `365 days` = 31 536 000.
	secondsPerYear = *uint256.NewInt(365 * 24 * 60 * 60)
)

// calcInterestRate is the utilization rate in RAY, capped at MAX_INTEREST_RATE_RAY: the base rate, plus the rate at
// optimum scaled by usage up to the kink, plus the add-on rate past it, each leg rounded up.
//
// port of UniPoolPairState._calcInterestRate.
func calcInterestRate(grossBorrowed, maxBorrowable *uint256.Int, p *interestParams) uint256.Int {
	if maxBorrowable.IsZero() {
		// the theoretical rate is infinite: cap
		return maxInterestRateRay
	}
	// each uintN parameter widens to uint256 before its checked product with the uint256 constant
	rate := fixedpoint.MulU(fixedpoint.BPSToRAY, uint64(p.InterestRateBaseBps))
	variableRateAtOptimum := fixedpoint.MulU(fixedpoint.BPSToRAY, uint64(p.InterestRateOptimalBps))
	// the exact kink test `usage > optimal`: BPS * grossBorrowed > maxBorrowable * params.optimalPointBps
	usage := fixedpoint.Mul(fixedpoint.BPS, grossBorrowed)
	optimal := fixedpoint.MulU(maxBorrowable, uint64(p.OptimalPointBps))
	if usage.Gt(&optimal) {
		variableRateAdd := fixedpoint.MulU(fixedpoint.BPSToRAY, uint64(p.InterestRateAddBps))
		rate = fixedpoint.Add(&rate, &variableRateAtOptimum)
		// round UP: variableRateAdd.mulDivUp(BPS * grossBorrowed - maxBorrowable * optimalPointBps,
		// maxBorrowable * (BPS - optimalPointBps)), every operator checked, the arguments left to right
		usage = fixedpoint.Mul(fixedpoint.BPS, grossBorrowed)
		optimal = fixedpoint.MulU(maxBorrowable, uint64(p.OptimalPointBps))
		excess := fixedpoint.Sub(&usage, &optimal)
		pastOptimal := fixedpoint.SubU(fixedpoint.BPS, uint64(p.OptimalPointBps))
		span := fixedpoint.Mul(maxBorrowable, &pastOptimal)
		add := fixedpoint.MulDivUp(&variableRateAdd, &excess, &span)
		rate = fixedpoint.Add(&rate, &add)
	} else {
		// round UP: grossBorrowed.mulDivUp(variableRateAtOptimum * BPS, params.optimalPointBps * maxBorrowable)
		scaled := fixedpoint.Mul(&variableRateAtOptimum, fixedpoint.BPS)
		span := fixedpoint.MulU(maxBorrowable, uint64(p.OptimalPointBps))
		add := fixedpoint.MulDivUp(grossBorrowed, &scaled, &span)
		rate = fixedpoint.Add(&rate, &add)
	}
	// cap: an unbounded rate would shift the tick scale too far or cause mass liquidation
	return fixedpoint.Min(&rate, &maxInterestRateRay)
}

// calcInterestMultiplier compounds a side's interest multiplier over elapsed seconds: RAY when totalBorrowed is
// zero, the multiplier itself when elapsed is zero, MAX_INTEREST_MULTIPLIER once it is reached; else
// M·(RAY + rate·elapsed/365 days)/RAY, both steps rounded up, capped at MAX_INTEREST_MULTIPLIER. totalBorrowed is
// the Solidity uint128 parameter.
//
// port of UniPoolPairState._calcInterestMultiplier.
func calcInterestMultiplier(elapsed, totalBorrowed, grossBorrowed, maxBorrowable *uint256.Int, p *interestParams, interestMultiplier *uint256.Int) uint256.Int {
	switch {
	case totalBorrowed.IsZero():
		return *fixedpoint.RAY
	case elapsed.IsZero():
		return *interestMultiplier
	case !interestMultiplier.Lt(&maxInterestMultiplier):
		// saturate at the domain cap: unbounded compounding overflows the product below
		return maxInterestMultiplier
	}
	// round UP: the period's rate accrues against the borrower
	rate := calcInterestRate(grossBorrowed, maxBorrowable, p)
	scaledInterestRate := fixedpoint.MulDivUp(&rate, elapsed, &secondsPerYear)
	// round UP: interestMultiplier.fullMulDivUp(RAY + scaledInterestRate, RAY).min(MAX_INTEREST_MULTIPLIER)
	factor := fixedpoint.Add(fixedpoint.RAY, &scaledInterestRate)
	multiplier := fixedpoint.FullMulDivUp(interestMultiplier, &factor, fixedpoint.RAY)
	return fixedpoint.Min(&multiplier, &maxInterestMultiplier)
}
