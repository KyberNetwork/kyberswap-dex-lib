//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/supplyindex"
)

// The port of UniPoolPairLiquidateCommit: a finished walk's commit, in its phases (both reserves and settled ledgers, both seizure
// credits, both junior write-downs). Not modelled: the events (_emitLiquidationCommitted, FrontingUnwound) and the
// SYNC_DIRTY tags (State._tagSync, _tagDebtSync: events only); none of them can revert but the
// FrontingUnwound argument `heldReserve.toUint128()`, which _bookHeldReserve evaluates (kept). The WriteDownLegs
// struct only carries the absorbed shares to the events, so the port keeps the front losses alone.
//
// _advanceRoom is liquidationAdvanceRoom: UniPoolPairClaim._advanceRoom is advanceRoom already (claim.go).

// commitLiquidation writes a finished walk's totals into the pair and folds each side's front loss into result.
//
// port of UniPoolPairLiquidateCommit.commit: an external library function, whose
// returned copy of result its caller assigns back; writing result in place is the same.
func (x *call) commitLiquidation(lastLiqTick0, lastLiqTick1 int32, result *liquidationResult) {
	x.updateLiquidationStorage(lastLiqTick0, lastLiqTick1, result)
}

// updateLiquidationStorage commits a pass in phases: both sides' reserves, then each walking side's settled ledger and
// the seizure credit on the other side, then each walking side's junior write-down off the settled ledger.
//
// port of UniPoolPairLiquidateCommit._updateLiquidationStorage.
func (x *call) updateLiquidationStorage(lastLiqTick0, lastLiqTick1 int32, result *liquidationResult) {
	liq0 := lastLiqTick0 != maxInt24
	liq1 := lastLiqTick1 != maxInt24
	x.s.Token[0].PricingReserve = result.Reserve0
	x.s.Token[1].PricingReserve = result.Reserve1
	if liq0 {
		x.settleBorrowedSide(0, &result.TotalAmount0, lastLiqTick0)
		x.creditSeizedCollateral(1, &result.TotalCollateral1, &result.TotalLentCollateral1, &result.CollateralShares1)
	}
	if liq1 {
		x.settleBorrowedSide(1, &result.TotalAmount1, lastLiqTick1)
		x.creditSeizedCollateral(0, &result.TotalCollateral0, &result.TotalLentCollateral0, &result.CollateralShares0)
	}
	if liq0 {
		_, frontLoss := x.commitJuniorWriteDown(0, true, result)
		result.FrontLoss0 = add128(&result.FrontLoss0, &frontLoss)
	}
	if liq1 {
		_, frontLoss := x.commitJuniorWriteDown(1, false, result)
		result.FrontLoss1 = add128(&result.FrontLoss1, &frontLoss)
	}
}

// settleBorrowedSide settles one borrowed side's loan ledger for a pass: totalBorrowed less the removed principal,
// clamped at zero, and the lowest populated tick from the last one liquidated up.
//
// port of UniPoolPairLiquidateCommit._settleBorrowedSide.
func (x *call) settleBorrowedSide(side uint8, totalAmount *uint256.Int, lastLiquidatedTick int32) {
	t := &x.s.Token[side]
	settled := fp.ZeroFloorSub(&t.TotalBorrowed, totalAmount)
	t.TotalBorrowed = low128(&settled)
	t.LowestTick = x.findLowestTick(side, lastLiquidatedTick)
}

// creditSeizedCollateral credits one side's seized collateral into its reserve share ledger: the lent principal out
// of lentCollatTotal, the non-lent part and the lent shares' unrepresented remainder folded in like a deposit, the
// lent shares re-homed into reserveShares.
//
// port of UniPoolPairLiquidateCommit._creditSeizedCollateral.
func (x *call) creditSeizedCollateral(side uint8, seizedCollateral, lentSeized, seizedShares *uint256.Int) {
	t := &x.s.Token[side]
	lentLeft := fp.ZeroFloorSub(&t.LentCollatTotal, lentSeized)
	t.LentCollatTotal = low128(&lentLeft)
	nonLent := fp.ZeroFloorSub(seizedCollateral, lentSeized)
	nonLentSeized := low128(&nonLent)
	unrepresented, unrepresentedFraction := supplyindex.Unrepresented(lentSeized, seizedShares, &t.SupplyIndex)
	amount := fp.Add(&nonLentSeized, &unrepresented)
	x.creditReserveInflow(side, &amount, &unrepresentedFraction)
	t.ReserveShares = add128(&t.ReserveShares, seizedShares)
}

// commitJuniorWriteDown is one side's phase-3 commit on the settled ledger: the cut settled first, then the front
// write-off, the dead-interest charge and the junior write-down. It returns the shares absorbed and the front loss.
//
// port of UniPoolPairLiquidateCommit._commitJuniorWriteDown.
func (x *call) commitJuniorWriteDown(side uint8, isToken0 bool, result *liquidationResult) (absorbed,
	frontLoss uint256.Int) {
	debtBefore, principalRemoved := result.DebtBefore1, result.TotalAmount1
	if isToken0 {
		debtBefore, principalRemoved = result.DebtBefore0, result.TotalAmount0
	}
	t := &x.s.Token[side]
	debtAfter := supplyindex.AggregateDebt(&t.ScaledBorrow, &t.InterestMultiplier)
	deadCut := x.settleUnrealizedCut(side, &debtAfter, &debtBefore, &principalRemoved)
	return x.chargeAndWriteDown(side, isToken0, &debtAfter, &debtBefore, &principalRemoved, &deadCut)
}

// chargeAndWriteDown is the front write-off, the dead-interest charge and the junior write-down, then the booking of
// the reserve they moved off the curve beyond the front loss.
//
// port of UniPoolPairLiquidateCommit._chargeAndWriteDown.
func (x *call) chargeAndWriteDown(side uint8, isToken0 bool, debtAfter, debtBefore, principalRemoved,
	deadCut *uint256.Int) (absorbed, frontLoss uint256.Int) {
	t := &x.s.Token[side]
	reserveBefore := t.PricingReserve
	frontLoss = x.writeOffFront(side, isToken0, debtAfter)
	x.chargeDeadSupplierInterest(side, debtAfter, debtBefore, principalRemoved, deadCut, &frontLoss)
	pricingReserve := fp.ZeroFloorSub(&t.PricingReserve, &frontLoss)
	loss := passLoss(debtBefore, debtAfter, &t.TotalBorrowed, principalRemoved, deadCut)
	absorbed = x.absorbJuniorLoss(side, &pricingReserve, &loss)
	moved := fp.Sub(&reserveBefore, &t.PricingReserve)
	held := fp.ZeroFloorSub(&moved, &frontLoss)
	x.bookHeldReserve(side, isToken0, &held)
	return absorbed, frontLoss
}

// absorbJuniorLoss commits juniorLoss to one side's reserve, share and dust ledgers and returns the shares burned.
//
// port of UniPoolPairLiquidateCommit._absorbJuniorLoss.
func (x *call) absorbJuniorLoss(side uint8, pricingReserve, loss *uint256.Int) uint256.Int {
	t := &x.s.Token[side]
	absorbed, reserveDust, reserveDustFraction, cappedReserve := juniorLoss(&t.ReserveShares, &t.TotalSupplyShares,
		&t.ReserveDust, &t.ReserveDustFraction, pricingReserve, loss, &t.SupplyIndex)
	t.PricingReserve = low128(&cappedReserve)
	absorbed128 := low128(&absorbed)
	t.ReserveShares = fp.Sub(&t.ReserveShares, &absorbed128)
	t.TotalSupplyShares = fp.Sub(&t.TotalSupplyShares, &absorbed128)
	t.ReserveDust = low128(&reserveDust)
	t.ReserveDustFraction = low96(&reserveDustFraction)
	return absorbed128
}

// bookHeldReserve books reserve a write-down moved off the curve while its cash stayed in the pair: it first returns
// the advance the write-down abandons (with the credit earlier passes booked), then the rest becomes a prepaid credit
// (the front ledger lowered, saturated at int128.min).
//
// port of UniPoolPairLiquidateCommit._bookHeldReserve.
func (x *call) bookHeldReserve(side uint8, isToken0 bool, heldReserve *uint256.Int) {
	t := &x.s.Token[side]
	held := *heldReserve
	creditReturned := false
	if t.SurplusAdvanced {
		var released uint256.Int
		released, creditReturned = x.releaseAbandonedAdvance(side, &held)
		held = fp.Sub(&held, &released)
	}
	if held.IsZero() && !creditReturned {
		return
	}
	// int256 frontedAfter = int256(token.frontedYield) - heldReserve.toInt256()
	heldSigned := fp.ToInt256(&held)
	frontedAfter := fp.SSub(&t.FrontedYield, &heldSigned)
	if frontedAfter.Slt(&minInt128) {
		frontedAfter = minInt128
	}
	t.FrontedYield = fp.ToInt128(&frontedAfter)
	// the FrontingUnwound event's argument heldReserve.toUint128() runs, and can revert
	fp.ToUint128(&held)
}

// chargeDeadSupplierInterest moves the senior slice of the pass's written-off supplier-net interest out of the curve
// reserve, at most the growth the senior book still holds, floored at zero.
//
// port of UniPoolPairLiquidateCommit._chargeDeadSupplierInterest.
func (x *call) chargeDeadSupplierInterest(side uint8, debtAfter, debtBefore, principalRemoved, deadCut,
	frontLoss *uint256.Int) {
	t := &x.s.Token[side]
	charge := deadSupplierCharge(debtBefore, debtAfter, principalRemoved, &t.ReserveShares, &t.TotalSupplyShares,
		deadCut, frontLoss)
	seniorPrincipal := fp.Add(&t.SupplyBalance, &t.LentOrderTotal)
	seniorPrincipal = fp.Add(&seniorPrincipal, &t.LentCollatTotal)
	growth := seniorGrowth(&t.ReserveShares, &t.TotalSupplyShares, &t.SupplyIndex, &seniorPrincipal)
	seniorNet := fp.Min(&charge, &growth)
	if seniorNet.IsZero() {
		return
	}
	charged := fp.ZeroFloorSub(&t.PricingReserve, &seniorNet)
	t.PricingReserve = low128(&charged)
}

// writeOffFront writes off the positive front the surviving supplier-net receivable no longer backs and returns the
// loss; a prepaid credit (a negative front) is untouched.
//
// port of UniPoolPairLiquidateCommit._writeOffFront.
func (x *call) writeOffFront(side uint8, isToken0 bool, debtAfter *uint256.Int) (frontLoss uint256.Int) {
	t := &x.s.Token[side]
	frontSigned := t.FrontedYield
	var front uint256.Int
	if frontSigned.Sign() > 0 {
		front = frontSigned
	}
	surviving := survivingSupplierInterest(debtAfter, &t.TotalBorrowed, &t.UnrealizedInterestCut)
	retainable := retainableFront(&surviving, &t.ScaledBorrow, &t.InterestMultiplier, &t.TotalBorrowed,
		&t.UnrealizedInterestCut, &t.InterestCutFraction)
	loss := fp.ZeroFloorSub(&front, &retainable)
	frontLoss = low128(&loss)
	kept := fp.Min(&front, &retainable)
	frontedAfter := low128(&kept)
	if frontSigned.Sign() > 0 {
		t.FrontedYield = signExtend128(&frontedAfter)
	}
	return frontLoss
}

// releaseAbandonedAdvance releases the surplus advance the surviving receivable no longer backs past the front the
// held cash leaves; the held cash past the front returns it first, and a standing credit (a negative front) returns
// the rest.
//
// port of UniPoolPairLiquidateCommit._releaseAbandonedAdvance.
func (x *call) releaseAbandonedAdvance(side uint8, heldReserve *uint256.Int) (released uint256.Int,
	creditReturned bool) {
	t := &x.s.Token[side]
	front := t.FrontedYield
	var posFront uint256.Int
	if front.Sign() > 0 {
		posFront = front
	}
	kept := fp.ZeroFloorSub(&posFront, heldReserve)
	room := x.liquidationAdvanceRoom(side, &kept)
	abandoned := x.clampSurplusAdvance(side, &room)
	pastFront := fp.ZeroFloorSub(heldReserve, &posFront)
	released = fp.Min(&abandoned, &pastFront)
	if front.Sign() < 0 && abandoned.Gt(&released) {
		// fromCredit = min(abandoned - released_, uint256(-int256(front)))
		rest := fp.Sub(&abandoned, &released)
		credit := fp.Neg(&front)
		fromCredit := fp.Min(&rest, &credit)
		// token.frontedYield = int128(int256(front) + int256(fromCredit))
		sum := fp.SAdd(&front, &fromCredit)
		t.FrontedYield = signExtend128(&sum)
		creditReturned = true
	}
	return released, creditReturned
}

// liquidationAdvanceRoom is the surviving supplier-net receivable a surplus advance may keep past posFront.
//
// port of UniPoolPairLiquidateCommit._advanceRoom.
func (x *call) liquidationAdvanceRoom(side uint8, posFront *uint256.Int) uint256.Int {
	t := &x.s.Token[side]
	debt := supplyindex.AggregateDebt(&t.ScaledBorrow, &t.InterestMultiplier)
	surviving := survivingSupplierInterest(&debt, &t.TotalBorrowed, &t.UnrealizedInterestCut)
	retainable := retainableFront(&surviving, &t.ScaledBorrow, &t.InterestMultiplier, &t.TotalBorrowed,
		&t.UnrealizedInterestCut, &t.InterestCutFraction)
	return fp.ZeroFloorSub(&retainable, posFront)
}

// settleUnrealizedCut settles one side's tracked unrealized cut for the pass, storing the survivors' slice, and
// returns the dead slice.
//
// port of UniPoolPairLiquidateCommit._settleUnrealizedCut.
func (x *call) settleUnrealizedCut(side uint8, debtAfter, debtBefore, principalRemoved *uint256.Int) uint256.Int {
	t := &x.s.Token[side]
	cutBefore := t.UnrealizedInterestCut
	if cutBefore.IsZero() {
		return zero
	}
	cutAfter, deadCut := splitPassCut(&cutBefore, debtAfter, debtBefore, &t.TotalBorrowed, principalRemoved)
	t.UnrealizedInterestCut = low128(&cutAfter)
	return deadCut
}

// minInt128 is type(int128).min as an int256 word. Read only.
var minInt128 = func() uint256.Int {
	var z uint256.Int
	z[1], z[2], z[3] = 1<<63, ^uint64(0), ^uint64(0)
	return z
}()
