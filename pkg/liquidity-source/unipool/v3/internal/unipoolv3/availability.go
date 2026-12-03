//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// The swap-reached part of UniPoolPairAvailability: the two-bucket side cap, the escrow attribution, the free reserve and the utilization
// surcharge ramp. The borrow and lent-order gates, the escrow availability and the projected partition are reached
// by no swap and are not ported. No `unchecked` block: every operator is checked.

// calcMaxBorrowable is the reserve-only borrow cap reserve·borrowLimitBps/BPS.
//
// port of UniPoolPairAvailability._calcMaxBorrowable.
func calcMaxBorrowable(reserve, borrowLimitBps *uint256.Int, roundUp bool) uint256.Int {
	if roundUp {
		return fp.FullMulDivUp(reserve, borrowLimitBps, fp.BPS)
	}
	return fp.FullMulDiv(reserve, borrowLimitBps, fp.BPS)
}

// calcCountedLent is the lent underlying that counts: lentTotal up to the lend budget lendFactorBps·reserve/BPS.
//
// port of UniPoolPairAvailability._calcCountedLent.
func calcCountedLent(reserve, lendFactorBps, lentTotal *uint256.Int) uint256.Int {
	// min(lentTotal, lendFactorBps.fullMulDiv(reserve, BPS))
	budget := fp.FullMulDiv(lendFactorBps, reserve, fp.BPS)
	return fp.Min(lentTotal, &budget)
}

// calcSideCap is one side's total borrow capacity borrowLimitBps·reserve + lendBorrowBps·counted lent.
//
// port of UniPoolPairAvailability._calcSideCap.
func calcSideCap(reserve, borrowLimitBps, lendBorrowBps, lendFactorBps, lentOrderTotal, lentCollatTotal,
	supplyBalance *uint256.Int, roundUp bool) uint256.Int {
	capTotal := calcMaxBorrowable(reserve, borrowLimitBps, roundUp)
	// _calcCountedLent(reserve, lendFactorBps, lentOrderTotal + lentCollatTotal + supplyBalance)
	sum := fp.Add(lentOrderTotal, lentCollatTotal)
	sum = fp.Add(&sum, supplyBalance)
	lentTotal := calcCountedLent(reserve, lendFactorBps, &sum)
	var lent uint256.Int
	if roundUp {
		lent = fp.FullMulDivUp(&lentTotal, lendBorrowBps, fp.BPS)
	} else {
		lent = fp.FullMulDiv(&lentTotal, lendBorrowBps, fp.BPS)
	}
	return fp.Add(&capTotal, &lent)
}

// posFront is max(frontedYield, 0): the debt-like slice of the signed front ledger.
//
// port of UniPoolPairAvailability._posFront.
func (x *call) posFront(side uint8) uint256.Int {
	// the int128 is held as its sign-extended two's-complement word: positive iff its int256 sign is
	fronted := &x.s.Token[side].FrontedYield
	if fronted.Sign() > 0 {
		return *fronted
	}
	return zero
}

// sideCap is calcSideCap on the side's ledger and the pair's two bucket knobs.
//
// port of UniPoolPairAvailability._sideCap.
func (x *call) sideCap(side uint8, roundUp bool) uint256.Int {
	t := &x.s.Token[side]
	borrowLimitBps := word(uint64(x.s.Pair.BorrowLimitBps))
	lendBorrowBps := word(uint64(x.s.Pair.LendBorrowBps))
	lendFactorBps := word(uint64(t.LendFactorBps))
	return calcSideCap(&t.PricingReserve, &borrowLimitBps, &lendBorrowBps, &lendFactorBps, &t.LentOrderTotal,
		&t.LentCollatTotal, &t.SupplyBalance, roundUp)
}

// withinSideCap reports whether totalBorrowed + max(frontedYield, 0) fits the side cap rounded down.
//
// port of UniPoolPairAvailability._withinSideCap.
func (x *call) withinSideCap(side uint8) bool {
	front := x.posFront(side)
	debt := fp.Add(&x.s.Token[side].TotalBorrowed, &front)
	capTotal := x.sideCap(side, false)
	return !debt.Gt(&capTotal)
}

// utilizationStartBps is the out-side depletion where the surcharge ramp starts: kink·borrowLimitBps/BPS, as a
// uint16.
//
// port of UniPoolPairAvailability._utilizationStartBps.
func utilizationStartBps(utilizationKinkBps, borrowLimitBps *uint256.Int) uint16 {
	t := fp.Mul(utilizationKinkBps, borrowLimitBps)
	t = fp.Div(&t, fp.BPS)
	return fp.ToUint16(&t)
}

// utilizationFeePipsAt is the surcharge ramp at one out-side state: 0 up to startBps of depletion, maxPips at full
// depletion, linear between, rounded up.
//
// port of UniPoolPairAvailability._utilizationFeePipsAt.
func utilizationFeePipsAt(attributed, reserve, startBps, maxPips *uint256.Int) uint256.Int {
	// attributed * BPS <= startBps * reserve
	scaled := fp.Mul(attributed, fp.BPS)
	start := fp.Mul(startBps, reserve)
	if !scaled.Gt(&start) {
		return zero
	}
	if !attributed.Lt(reserve) {
		return *maxPips
	}
	// maxPips.fullMulDivUp(attributed * BPS - startBps * reserve, reserve * (BPS - startBps)): the two products are
	// the guard's, which did not overflow
	num := fp.Sub(&scaled, &start)
	span := fp.Sub(fp.BPS, startBps)
	den := fp.Mul(reserve, &span)
	return fp.FullMulDivUp(maxPips, &num, &den)
}

// lendBudget is the side's shared lend budget lendFactorBps·pricingReserve/BPS.
//
// port of UniPoolPairAvailability._lendBudget.
func (x *call) lendBudget(side uint8, pricingReserve *uint256.Int) uint256.Int {
	lendFactorBps := word(uint64(x.s.Token[side].LendFactorBps))
	return fp.FullMulDiv(&lendFactorBps, pricingReserve, fp.BPS)
}

// calcEscrowAttribution is the debt slice attributed to the lent escrows: the pro-rata share debt·capLent/capTotal,
// floored at debt − reserve, capped at the lendable total.
//
// port of UniPoolPairAvailability._calcEscrowAttribution.
func calcEscrowAttribution(debt, pricingReserve, borrowLimitBps, lendBorrowBps, lentTotal,
	lendableTotal *uint256.Int) uint256.Int {
	capLent := fp.FullMulDiv(lentTotal, lendBorrowBps, fp.BPS)
	// capTotal = _calcMaxBorrowable(pricingReserve, borrowLimitBps, false) + capLent
	capTotal := calcMaxBorrowable(pricingReserve, borrowLimitBps, false)
	capTotal = fp.Add(&capTotal, &capLent)
	var share uint256.Int
	if !capTotal.IsZero() {
		share = fp.FullMulDiv(debt, &capLent, &capTotal)
	}
	// min(lendableTotal, max(share, debt.zeroFloorSub(pricingReserve)))
	overflow := fp.ZeroFloorSub(debt, pricingReserve)
	floored := fp.Max(&share, &overflow)
	return fp.Min(lendableTotal, &floored)
}

// escrowAttribution is calcEscrowAttribution of the side's totalBorrowed + max(frontedYield, 0).
//
// port of UniPoolPairAvailability._escrowAttribution.
func (x *call) escrowAttribution(side uint8) uint256.Int {
	t := &x.s.Token[side]
	front := x.posFront(side)
	debt := fp.Add(&t.TotalBorrowed, &front)
	if debt.IsZero() {
		return zero
	}
	borrowLimitBps := word(uint64(x.s.Pair.BorrowLimitBps))
	lendBorrowBps := word(uint64(x.s.Pair.LendBorrowBps))
	// _calcCountedLent(token.pricingReserve, token.lendFactorBps, lentOrderTotal + lentCollatTotal + supplyBalance)
	lendFactorBps := word(uint64(t.LendFactorBps))
	sum := fp.Add(&t.LentOrderTotal, &t.LentCollatTotal)
	sum = fp.Add(&sum, &t.SupplyBalance)
	counted := calcCountedLent(&t.PricingReserve, &lendFactorBps, &sum)
	// min(lentOrderTotal, orderBalance) + min(lentCollatTotal, collateralBalance) + supplyBalance
	orders := fp.Min(&t.LentOrderTotal, &t.OrderBalance)
	collateral := fp.Min(&t.LentCollatTotal, &t.CollateralBalance)
	lendable := fp.Add(&orders, &collateral)
	lendable = fp.Add(&lendable, &t.SupplyBalance)
	return calcEscrowAttribution(&debt, &t.PricingReserve, &borrowLimitBps, &lendBorrowBps, &counted, &lendable)
}

// freeReserve is the side's pricing reserve not attributed to debt: the depth a curve residual may draw.
//
// port of UniPoolPairAvailability._freeReserve.
func (x *call) freeReserve(side uint8) uint256.Int {
	spill := x.escrowAttribution(side)
	return x.freeReserveFromSpill(side, &spill)
}

// freeReserveFromSpill is pricingReserve − (totalBorrowed + max(frontedYield, 0) − escrowSpill), floored at zero.
//
// port of UniPoolPairAvailability._freeReserveFromSpill.
func (x *call) freeReserveFromSpill(side uint8, escrowSpill *uint256.Int) uint256.Int {
	t := &x.s.Token[side]
	front := x.posFront(side)
	// uint256(token.pricingReserve).zeroFloorSub(uint256(token.totalBorrowed) + _posFront(token) - escrowSpill)
	attributed := fp.Add(&t.TotalBorrowed, &front)
	attributed = fp.Sub(&attributed, escrowSpill)
	return fp.ZeroFloorSub(&t.PricingReserve, &attributed)
}
