//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/supplyindex"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tickmath"
)

// The swap-reached part of UniPoolPairLiquidate: the swap preamble's liquidation walk. stabilizeEntryFencedOut is the swap's entry: the accrual, then liquidateUntilStable (the idle check, the plan, the bounded passes, the
// park verdict), then the parked fence on the OUT side. The exec walk (_processLiquidation and its tick loop, the
// domain gate, the per-tick ledger settle) commits through liquidate_commit.go; its view twin (_computeStableLiquidation
// and the projections) runs in the plan, liquidate_preview.go.
//
// Not ported, reached by no swap: liquidateExternal, stabilize, distributeProtocolFees, stabilizeEntry,
// stabilizeEntryFenced, stabilizeEntryWithState, _computeFencedOut (the keeper's and the other doors' entries). Not modelled: _emitLiquidatedTick (the LiquidatedTick event) and State._tagSync (the SYNC_DIRTY
// transient slot, events only); neither can revert.
//
// The Solidity memory structs are Go structs passed by pointer where an internal call shares them (the result
// accumulator, the effects, the gate context, the preview's cross-pass state), and by value where the Solidity copies
// them: across an external library call (LiquidateCommit.commit, LiquidatePreview.planLiquidation, whose arguments
// and returns the ABI copies) and where a callee only rebinds its parameter (_liquidate's `entry`). Every operator is
// checked except the two `unchecked` increments of _computeTicksLoop and the walk's rawAdd, which wrap as on chain;
// a narrowing cast truncates as the EVM does (low128, low96, signExtend128).

// The preamble's bounds.
const (
	// preambleLiquidationIter is PREAMBLE_LIQUIDATION_ITER: the tick budget of the preamble's settle.
	preambleLiquidationIter = 64
	// preambleLiquidationPasses is PREAMBLE_LIQUIDATION_PASSES: the passes of the bounded convergence.
	preambleLiquidationPasses = 8
)

// The int24 sentinels the walks use: type(int24).max ("no tick", "sweep all") and type(int24).min ("skip").
const (
	maxInt24 int32 = 1<<23 - 1
	minInt24 int32 = -1 << 23
)

// liquidationBudget is the preamble's tick budget as the uint256 the walks compare against. Read only.
var liquidationBudget = word(preambleLiquidationIter)

// liquidationResult is UniPoolTypes.LiquidationResult. The uint128 fields are uint256.Int
// below 2^128; their `+=` are checked at 128 bits (add128).
type liquidationResult struct {
	LiquidatedTicks0, LiquidatedTicks1, TotalPositions0, TotalPositions1             uint256.Int
	TotalAmount0, TotalAmount1, TotalCollateral0, TotalCollateral1                   uint256.Int // uint128
	TotalLentCollateral0, TotalLentCollateral1, CollateralShares0, CollateralShares1 uint256.Int // uint128
	Reserve0, Reserve1                                                               uint256.Int // uint128
	DebtBefore0, DebtBefore1                                                         uint256.Int
	FrontLoss0, FrontLoss1                                                           uint256.Int // uint128
	Parked0, Parked1                                                                 bool
}

// liquidationEffects is UniPoolPairLiquidate.LiquidationEffects: one walk's
// accumulator.
type liquidationEffects struct {
	TotalLoans                    uint256.Int
	DecreaseBorrowedReserve       uint256.Int // uint128
	IncreaseCollateralReserve     uint256.Int // uint128
	IncreaseLentCollateralReserve uint256.Int // uint128
	SeizedCollateralShares        uint256.Int // uint128
	RealizedFeeBefore             uint256.Int
	UnrealizedCutBefore           uint256.Int
	UnpaidBefore                  uint256.Int
	ScaledDebtRemoved             uint256.Int
	ScaledBorrow                  uint256.Int
	TotalBorrowedBefore           uint256.Int
	InterestMultiplier            uint256.Int
	ProtocolFeesAccumulated       uint256.Int // uint128
}

// sideProjection is UniPoolPairLiquidate.SideProjection: one side's projected
// post-settle ledger in the view twin.
type sideProjection struct {
	ScaledBorrow          uint256.Int
	TotalBorrowed         uint256.Int
	ReserveShares         uint256.Int
	TotalSupplyShares     uint256.Int
	FrontedYield          uint256.Int
	ReserveDust           uint256.Int
	ReserveDustFraction   uint256.Int
	SupplyIndex           uint256.Int
	InterestMultiplier    uint256.Int
	UnrealizedInterestCut uint256.Int
	InterestCutFraction   uint256.Int
	SeniorPrincipal       uint256.Int
	LentCollatTotal       uint256.Int
}

// previewPass is UniPoolPairLiquidate.PreviewPass: the preview's cross-pass state.
type previewPass struct {
	P0, P1                            sideProjection
	Last0, Last1                      int32 // int24
	ArmedWork, LeftDomain, Liq0, Liq1 bool
	Solves                            planSolves
}

// gateBasis is UniPoolPairLiquidate.GateBasis: the walk-entry ledger the gate's
// front-loss projection prices off.
type gateBasis struct {
	Front, ScaledBorrow, TotalBorrowed, InterestCut, InterestCutFraction, Multiplier uint256.Int
	SeniorBook                                                                       bool
}

// gateContext is UniPoolPairLiquidate.GateContext: one side's domain-gate context.
type gateContext struct {
	Armed, IsToken0                  bool
	BaseBorrowed, BaseCollateral     uint256.Int // uint128
	Precision0, Precision1           uint256.Int
	PriceScale                       uint256.Int
	SeniorBook                       bool
	ConsumedDead, ConsumedScaledDebt uint256.Int
	Basis                            gateBasis
}

// entryTicks is UniPoolPairLiquidate.EntryTicks: both sides' walk-entry thresholds.
type entryTicks struct {
	Known            bool
	Tick0, Tick1     int32 // int24
	Priced0, Priced1 bool
}

// planSolves is UniPoolPairLiquidate.PlanSolves: what the walk plan solved, handed to
// the commit it admits.
type planSolves struct {
	Settled                          curveSolve
	Rebased                          entryTicks
	RebasedReserve0, RebasedReserve1 uint256.Int // uint128
}

// stabilizeEntryFencedOut is the swap's preamble: the accrual, the bounded settle, and the fence that refuses a swap
// taking OUT a side the walk left parked (LiquidationParked). A first pass whose summed spend reaches the budget
// re-reads each side's due ticks at the commit, so the other side's spend never opens this side's fence.
//
// port of UniPoolPairLiquidate.stabilizeEntryFencedOut.
func (x *call) stabilizeEntryFencedOut(isToken0Out bool) {
	state := x.updateState()
	res := x.liquidateUntilStable(&state)
	spent := fp.Add(&res.LiquidatedTicks0, &res.LiquidatedTicks1)
	if !spent.Lt(&liquidationBudget) {
		res.Parked0, res.Parked1 = false, false
		x.parkTicksDueAtCommit(&res, &state)
	}
	parked := res.Parked1
	if isToken0Out {
		parked = res.Parked0
	}
	if parked {
		revert.Throw(revert.ErrUniPoolPairLiquidationParked)
	}
}

// liquidate is one liquidation pass over both sides at the given thresholds (priced here when unknown): both walks,
// then, when either settled a tick, the commit, the plan's solve seeded into the spot cache where the commit holds
// its reserves, and the curve checkpoint refresh. unpriceable reports a settling pass whose committed state failed
// the re-solve.
//
// port of UniPoolPairLiquidate._liquidate.
func (x *call) liquidate(maxIter *uint256.Int, state *updatedState, entry entryTicks, settled *curveSolve) (
	result liquidationResult, unpriceable bool) {
	result.Reserve0 = x.s.Token[0].PricingReserve
	result.Reserve1 = x.s.Token[1].PricingReserve
	if !entry.Known {
		entry, _ = x.entryTicks(state, &result)
	}
	lastLiqTick0 := x.processLiquidation(true, maxIter, entry.Tick0, entry.Priced0, &result)
	lastLiqTick1 := x.processLiquidation(false, maxIter, entry.Tick1, entry.Priced1, &result)
	if lastLiqTick0 != maxInt24 || lastLiqTick1 != maxInt24 {
		// result_ = LiquidateCommit.commit(lastLiqTick0, lastLiqTick1, result_): the external call returns the
		// totals it wrote, the same accumulator with the front losses folded in
		x.commitLiquidation(lastLiqTick0, lastLiqTick1, &result)
		if x.s.Token[0].PricingReserve.Eq(&settled.Reserve0) && x.s.Token[1].PricingReserve.Eq(&settled.Reserve1) {
			x.seedSpotCache(settled)
		}
		unpriceable = !x.refreshCurveCheckpoint()
	}
	return result, unpriceable
}

// refreshCurveCheckpoint re-baselines D, the virtual price, the profit checkpoint and the repeg oracle to the
// committed reserves; false when they are outside the priceable domain (the checkpoint kept, flagged unsolved). The
// oracle-group tag it sets on success is SYNC_DIRTY's (events only).
//
// port of UniPoolPairLiquidate._refreshCurveCheckpoint.
func (x *call) refreshCurveCheckpoint() bool {
	supply := x.lpSupply()
	return x.refreshCheckpoint(&supply)
}

// liquidateUntilStable settles the due liquidations within the preamble's budget and records the parked verdict for
// the transaction. With no tick due on either side (the idle check) it settles nothing and records both sides
// unparked.
//
// port of UniPoolPairLiquidate.liquidateUntilStable.
func (x *call) liquidateUntilStable(state *updatedState) (result liquidationResult) {
	status, tick0, tick1 := x.parkTicksDueAtCommit(&result, state)
	if !result.Parked0 && !result.Parked1 {
		x.setParked(false, false)
		return result
	}
	return x.settleUntilStable(state, x.seededEntryTicks(status, tick0, tick1))
}

// settleUntilStable is liquidateUntilStable once a tick is due: the plan (a refused one parks the sides it names and
// commits nothing), the first walk, then fold passes while a pass admits something and both bounds hold; the
// committed reserves, the verdict recorded for the transaction, and LiquidationUnpriceable when an admitted plan's
// last commit failed the re-solve.
//
// port of UniPoolPairLiquidate._settleUntilStable.
func (x *call) settleUntilStable(state *updatedState, entry entryTicks) (result liquidationResult) {
	budget := &liquidationBudget
	planned, admits, work0, work1, solves := x.plan(budget, state, true, entry)
	if planned && !admits {
		x.setParked(work0, work1)
		return x.parkedResult(work0, work1)
	}
	result, unpriceable := x.liquidate(budget, state, entry, &solves.Settled)
	spent := fp.Add(&result.LiquidatedTicks0, &result.LiquidatedTicks1)
	if !spent.Lt(budget) {
		result.Parked0, result.Parked1 = true, true
	} else if !spent.IsZero() {
		idle := false
		for pass := 1; pass < preambleLiquidationPasses; pass++ {
			admitted := spent
			left := fp.Sub(budget, &spent)
			passUnpriceable := x.foldPass(&result, &left, state, &solves)
			spent = fp.Add(&result.LiquidatedTicks0, &result.LiquidatedTicks1)
			if spent.Eq(&admitted) {
				idle = true
				break
			}
			unpriceable = passUnpriceable
			if !spent.Lt(budget) {
				break
			}
		}
		if !idle {
			x.parkTicksDueAtCommit(&result, state)
		}
	}
	result.Reserve0 = x.s.Token[0].PricingReserve
	result.Reserve1 = x.s.Token[1].PricingReserve
	x.setParked(result.Parked0, result.Parked1)
	// require(!planned || !unpriceable, UniPoolPairLiquidationUnpriceable())
	if planned && unpriceable {
		revert.Throw(revert.ErrUniPoolPairLiquidationUnpriceable)
	}
	return result
}

// foldPass runs one further pass at the plan's second-pass thresholds (where the commit holds their reserves) and
// folds its legs into the running accumulator; the park flags are the last walk's. It reports whether that pass's
// committed state failed the re-solve (meaningful only when it settled a tick).
//
// port of UniPoolPairLiquidate._foldPass.
func (x *call) foldPass(result *liquidationResult, maxIter *uint256.Int, state *updatedState, solves *planSolves) bool {
	second, unpriceable := x.liquidate(maxIter, state, x.rebasedEntry(solves), &solves.Settled)
	result.LiquidatedTicks0 = fp.Add(&result.LiquidatedTicks0, &second.LiquidatedTicks0)
	result.LiquidatedTicks1 = fp.Add(&result.LiquidatedTicks1, &second.LiquidatedTicks1)
	result.TotalPositions0 = fp.Add(&result.TotalPositions0, &second.TotalPositions0)
	result.TotalPositions1 = fp.Add(&result.TotalPositions1, &second.TotalPositions1)
	result.TotalAmount0 = add128(&result.TotalAmount0, &second.TotalAmount0)
	result.TotalAmount1 = add128(&result.TotalAmount1, &second.TotalAmount1)
	result.TotalCollateral0 = add128(&result.TotalCollateral0, &second.TotalCollateral0)
	result.TotalCollateral1 = add128(&result.TotalCollateral1, &second.TotalCollateral1)
	result.TotalLentCollateral0 = add128(&result.TotalLentCollateral0, &second.TotalLentCollateral0)
	result.TotalLentCollateral1 = add128(&result.TotalLentCollateral1, &second.TotalLentCollateral1)
	result.CollateralShares0 = add128(&result.CollateralShares0, &second.CollateralShares0)
	result.CollateralShares1 = add128(&result.CollateralShares1, &second.CollateralShares1)
	result.FrontLoss0 = add128(&result.FrontLoss0, &second.FrontLoss0)
	result.FrontLoss1 = add128(&result.FrontLoss1, &second.FrontLoss1)
	result.Parked0 = second.Parked0
	result.Parked1 = second.Parked1
	return unpriceable
}

// parkTicksDueAtCommit parks each side whose next walk, priced at the committed reserves, finds a due tick, after
// caching the committed solve; it writes the committed reserves into result. With no loan on either side it solves
// nothing and returns the zero status and ticks.
//
// port of UniPoolPairLiquidate._parkTicksDueAtCommit.
func (x *call) parkTicksDueAtCommit(result *liquidationResult, state *updatedState) (status curve.Priceability,
	tick0, tick1 int32) {
	result.Reserve0 = x.s.Token[0].PricingReserve
	result.Reserve1 = x.s.Token[1].PricingReserve
	loans0 := x.hasLoans(0)
	loans1 := x.hasLoans(1)
	if !loans0 && !loans1 {
		return status, tick0, tick1
	}
	var m0, m1 uint256.Int
	if loans0 {
		m0 = state.InterestMultiplier0
	}
	if loans1 {
		m1 = state.InterestMultiplier1
	}
	status, tick0, tick1 = x.cacheCommittedLendingTicks(&m0, &m1)
	if status == curve.OutOfRatio {
		tick0, tick1 = x.outOfRatioTicks(result, loans0, loans1)
	}
	if x.tickDue(0, x.resumeTick(0, maxInt24), tick0) {
		result.Parked0 = true
	}
	if x.tickDue(1, x.resumeTick(1, maxInt24), tick1) {
		result.Parked1 = true
	}
	return status, tick0, tick1
}

// seededEntryTicks are the thresholds entryTicks prices at the committed reserves, from the due check's solve: a
// side's gate arms only with a loan open and the reserves Priced.
//
// port of UniPoolPairLiquidate._seededEntryTicks.
func (x *call) seededEntryTicks(status curve.Priceability, tick0, tick1 int32) (entry entryTicks) {
	entry.Known, entry.Tick0, entry.Tick1 = true, tick0, tick1
	entry.Priced0 = x.hasLoans(0) && status == curve.Priced
	entry.Priced1 = x.hasLoans(1) && status == curve.Priced
	return entry
}

// plan is the walk plan's verdict (planLiquidation); a pool with no open loan plans nothing.
//
// port of UniPoolPairLiquidate._plan.
func (x *call) plan(budget *uint256.Int, state *updatedState, untilStable bool, entry entryTicks) (planned, admits,
	work0, work1 bool, solves planSolves) {
	if !x.hasLoans(0) && !x.hasLoans(1) {
		return false, true, false, false, solves
	}
	return x.planLiquidation(budget, state, untilStable, entry)
}

// rebasedEntry is the plan's second-pass thresholds when the commit holds the reserves they priced (a side the commit
// emptied prices as entryTicks prices a loan-free side), else unknown ones.
//
// port of UniPoolPairLiquidate._rebasedEntry.
func (x *call) rebasedEntry(solves *planSolves) (entry entryTicks) {
	rebased := &solves.Rebased
	if !rebased.Known || !x.s.Token[0].PricingReserve.Eq(&solves.RebasedReserve0) ||
		!x.s.Token[1].PricingReserve.Eq(&solves.RebasedReserve1) {
		return entry
	}
	entry.Known = true
	if x.hasLoans(0) {
		entry.Tick0, entry.Priced0 = rebased.Tick0, rebased.Priced0
	} else {
		entry.Tick0, entry.Priced0 = minInt24, false
	}
	if x.hasLoans(1) {
		entry.Tick1, entry.Priced1 = rebased.Tick1, rebased.Priced1
	} else {
		entry.Tick1, entry.Priced1 = minInt24, false
	}
	return entry
}

// parkedResult is a refused plan's result: the named sides parked at the untouched committed reserves.
//
// port of UniPoolPairLiquidate._parkedResult.
func (x *call) parkedResult(park0, park1 bool) (result liquidationResult) {
	result.Parked0, result.Parked1 = park0, park1
	result.Reserve0 = x.s.Token[0].PricingReserve
	result.Reserve1 = x.s.Token[1].PricingReserve
	return result
}

// entryTicks are both sides' thresholds at result's reserves (int24.min for a side without loans): each side's
// lending tick, or its orientation sentinel on an OutOfRatio curve; a side's gate arms only on a Priced threshold.
// solve is the raw solve they priced off, unknown when no side has loans.
//
// port of UniPoolPairLiquidate._entryTicks.
func (x *call) entryTicks(state *updatedState, result *liquidationResult) (entry entryTicks, solve curveSolve) {
	entry.Known = true
	loans0 := x.hasLoans(0)
	loans1 := x.hasLoans(1)
	if !loans0 && !loans1 {
		entry.Tick0, entry.Tick1 = minInt24, minInt24
		return entry, solve
	}
	var m0, m1 uint256.Int
	if loans0 {
		m0 = state.InterestMultiplier0
	}
	if loans1 {
		m1 = state.InterestMultiplier1
	}
	var status curve.Priceability
	status, entry.Tick0, entry.Tick1, solve = x.lendingTicks(&result.Reserve0, &result.Reserve1, &m0, &m1)
	if status == curve.OutOfRatio {
		entry.Tick0, entry.Tick1 = x.outOfRatioTicks(result, loans0, loans1)
		return entry, solve
	}
	entry.Priced0 = loans0 && status == curve.Priced
	entry.Priced1 = loans1 && status == curve.Priced
	return entry, solve
}

// juniorLoss absorbs a realized loss on the junior claim (the LP basis): a senior-less side's loss is floored at the
// claim above the curve reserve, the reserve shares are burned by the outflow fold, and the curve reserve is capped
// at the post-loss claim.
//
// port of UniPoolPairLiquidate._juniorLoss.
func juniorLoss(reserveShares, totalSupplyShares, reserveDust, reserveDustFraction, pricingReserve, loss,
	supplyIndex *uint256.Int) (absorbed, reserveDust_, reserveDustFraction_, pricingReserve_ uint256.Int) {
	claim := supplyindex.LpPricingBasis(reserveShares, supplyIndex, reserveDust, reserveDustFraction)
	l := *loss
	if !totalSupplyShares.Gt(reserveShares) {
		above := fp.ZeroFloorSub(&claim, pricingReserve)
		l = fp.Min(&l, &above)
	}
	absorbed, reserveDust_, reserveDustFraction_ = supplyindex.FoldReserveOutflow(&l, reserveShares, reserveDust,
		reserveDustFraction, supplyIndex)
	kept := fp.ZeroFloorSub(&claim, &l)
	pricingReserve_ = fp.Min(pricingReserve, &kept)
	return absorbed, reserveDust_, reserveDustFraction_, pricingReserve_
}

// retainableFront is the front a write-down may keep: the surviving supplier-net receivable on the UP basis, capped
// at the cash-anchored DOWN receivable.
//
// port of UniPoolPairLiquidate._retainableFront.
func retainableFront(survivingSupplierInterest, scaledBorrow, interestMultiplier, totalBorrowed, unrealizedInterestCut,
	cutFraction *uint256.Int) uint256.Int {
	unpaid := supplyindex.SupplierUnpaidInterest(scaledBorrow, interestMultiplier, totalBorrowed, unrealizedInterestCut,
		cutFraction)
	return fp.Min(survivingSupplierInterest, &unpaid)
}

// survivingSupplierInterest is the surviving loans' accrued interest net of the tracked protocol cut; zero once the
// side's principal is gone.
//
// port of UniPoolPairLiquidate._survivingSupplierInterest.
func survivingSupplierInterest(debtAfter, totalBorrowed, survivingCut *uint256.Int) uint256.Int {
	var survivingInterest uint256.Int
	if !totalBorrowed.IsZero() {
		survivingInterest = fp.ZeroFloorSub(debtAfter, totalBorrowed)
	}
	return fp.ZeroFloorSub(&survivingInterest, survivingCut)
}

// passLoss is the value a pass takes out of one side's claims: the removed principal plus the supplier-net interest
// that died with it.
//
// port of UniPoolPairLiquidate._passLoss.
func passLoss(debtBefore, debtAfter, totalBorrowed, principalRemoved, deadCut *uint256.Int) uint256.Int {
	var survivingDebt uint256.Int
	if !totalBorrowed.IsZero() {
		survivingDebt = *debtAfter
	}
	dead := fp.ZeroFloorSub(debtBefore, &survivingDebt)
	dead = fp.ZeroFloorSub(&dead, principalRemoved)
	dead = fp.ZeroFloorSub(&dead, deadCut)
	return fp.Add(principalRemoved, &dead)
}

// splitPassCut splits one side's tracked unrealized cut for a pass: the survivors' pro-rata slice and the dead slice
// written off with the interest it was booked on; a fully-unwound side carries none.
//
// port of UniPoolPairLiquidate._splitPassCut.
func splitPassCut(cutBefore, debtAfter, debtBefore, totalBorrowed, principalRemoved *uint256.Int) (cutAfter,
	deadCut uint256.Int) {
	if cutBefore.IsZero() {
		return zero, zero
	}
	if totalBorrowed.IsZero() {
		return zero, *cutBefore
	}
	before := fp.Add(totalBorrowed, principalRemoved)
	unpaidBefore := fp.ZeroFloorSub(debtBefore, &before)
	unpaidAfter := fp.ZeroFloorSub(debtAfter, totalBorrowed)
	return supplyindex.SplitInterestCut(cutBefore, &unpaidBefore, &unpaidAfter)
}

// deadSupplierCharge is the pass's senior dead-interest charge: the written-off interest's senior, supplier-net
// slice, capped at what the front write-off left of it.
//
// port of UniPoolPairLiquidate._deadSupplierCharge.
func deadSupplierCharge(debtBefore, debtAfter, principalRemoved, reserveShares, totalSupplyShares, deadCut,
	frontLoss *uint256.Int) uint256.Int {
	if debtBefore.IsZero() || totalSupplyShares.IsZero() {
		return zero
	}
	deadInterest := fp.ZeroFloorSub(debtBefore, debtAfter)
	deadInterest = fp.ZeroFloorSub(&deadInterest, principalRemoved)
	if deadInterest.IsZero() {
		return zero
	}
	senior := fp.ZeroFloorSub(totalSupplyShares, reserveShares)
	slice := seniorDeadSlice(&deadInterest, deadCut, &senior, totalSupplyShares)
	left := fp.ZeroFloorSub(&deadInterest, deadCut)
	left = fp.ZeroFloorSub(&left, frontLoss)
	return fp.Min(&slice, &left)
}

// seniorDeadSlice is the senior, supplier-net slice of a pass's written-off interest, rounded down.
//
// port of UniPoolPairLiquidate._seniorDeadSlice.
func seniorDeadSlice(deadInterest, deadCut, senior, tss *uint256.Int) uint256.Int {
	net := fp.ZeroFloorSub(deadInterest, deadCut)
	return fp.FullMulDiv(&net, senior, tss)
}

// seniorGrowth is the interest the live senior book was credited and still holds, rounded down.
//
// port of UniPoolPairLiquidate._seniorGrowth.
func seniorGrowth(reserveShares, totalSupplyShares, supplyIndex, seniorPrincipal *uint256.Int) uint256.Int {
	senior := fp.ZeroFloorSub(totalSupplyShares, reserveShares)
	value := fp.FullMulDiv(&senior, supplyIndex, fp.RAY)
	return fp.ZeroFloorSub(&value, seniorPrincipal)
}

// processLiquidation walks one side's underwater ticks up to currentTick, settling each the gate admits, and writes
// the walk's ledger; it returns the last tick it settled, int24.max when none.
//
// port of UniPoolPairLiquidate._processLiquidation.
func (x *call) processLiquidation(isToken0 bool, maxIter *uint256.Int, currentTick int32, armed bool,
	result *liquidationResult) (lastLiquidatedTick int32) {
	lastLiquidatedTick = maxInt24
	side := sideOf(isToken0)
	t := &x.s.Token[side]
	if !x.hasLoans(side) {
		return lastLiquidatedTick
	}
	iTick := t.LowestTick
	if iTick > currentTick {
		return lastLiquidatedTick
	}
	debtBefore := &result.DebtBefore1
	if isToken0 {
		debtBefore = &result.DebtBefore0
	}
	*debtBefore = supplyindex.AggregateDebt(&t.ScaledBorrow, &t.InterestMultiplier)
	var effects liquidationEffects
	effects.UnrealizedCutBefore = t.UnrealizedInterestCut
	effects.RealizedFeeBefore = supplyindex.RealizedFeeReserve(&t.ProtocolFeesAccumulated, &effects.UnrealizedCutBefore)
	effects.UnpaidBefore = fp.ZeroFloorSub(debtBefore, &t.TotalBorrowed)
	effects.ScaledBorrow = t.ScaledBorrow
	effects.TotalBorrowedBefore = t.TotalBorrowed
	effects.InterestMultiplier = t.InterestMultiplier
	effects.ProtocolFeesAccumulated = t.ProtocolFeesAccumulated
	basis := x.storageGateBasis(side)
	gate := x.buildGateContext(isToken0, armed, result, &basis)
	lastLiquidatedTick = x.liquidateTicksLoop(side, &gate, maxIter, currentTick, iTick, &effects, result)
	if lastLiquidatedTick != maxInt24 {
		x.writeWalkLedger(side, 1-side, &effects)
	}
	return lastLiquidatedTick
}

// storageGateBasis is the exec walk's front-loss basis, read off the live ledger (the positive front only).
//
// port of UniPoolPairLiquidate._storageGateBasis.
func (x *call) storageGateBasis(side uint8) (basis gateBasis) {
	t := &x.s.Token[side]
	if t.FrontedYield.Sign() > 0 {
		basis.Front = t.FrontedYield
	}
	basis.ScaledBorrow = t.ScaledBorrow
	basis.TotalBorrowed = t.TotalBorrowed
	basis.InterestCut = t.UnrealizedInterestCut
	basis.InterestCutFraction = t.InterestCutFraction
	basis.Multiplier = t.InterestMultiplier
	basis.SeniorBook = t.TotalSupplyShares.Gt(&t.ReserveShares)
	return basis
}

// projectedGateBasis is the view twin's front-loss basis, read off the pass projection.
//
// port of UniPoolPairLiquidate._projectedGateBasis.
func projectedGateBasis(pass *previewPass, isToken0 bool) (basis gateBasis) {
	p := &pass.P1
	if isToken0 {
		p = &pass.P0
	}
	basis.Front = p.FrontedYield
	basis.ScaledBorrow = p.ScaledBorrow
	basis.TotalBorrowed = p.TotalBorrowed
	basis.InterestCut = p.UnrealizedInterestCut
	basis.InterestCutFraction = p.InterestCutFraction
	basis.Multiplier = p.InterestMultiplier
	basis.SeniorBook = p.TotalSupplyShares.Gt(&p.ReserveShares)
	return basis
}

// buildGateContext is one walk's domain-gate context at result's reserves; zero but isToken0 while disarmed.
//
// port of UniPoolPairLiquidate._buildGateContext.
func (x *call) buildGateContext(isToken0, armed bool, result *liquidationResult, basis *gateBasis) (gate gateContext) {
	gate.IsToken0 = isToken0
	if !armed {
		return gate
	}
	gate.Armed = true
	gate.Basis = *basis
	if isToken0 {
		gate.BaseBorrowed, gate.BaseCollateral = result.Reserve0, result.Reserve1
	} else {
		gate.BaseBorrowed, gate.BaseCollateral = result.Reserve1, result.Reserve0
	}
	p := &x.s.Pair
	gate.Precision0 = word(p.Precision0)
	gate.Precision1 = word(p.Precision1)
	gate.PriceScale = p.PriceScale
	gate.SeniorBook = basis.SeniorBook
	return gate
}

// gateAdmitsTick is whether the domain gate admits settling one more tick: the projected write-down fits the
// reserve, and the projected balances clear the solve's cheap acceptance (MIN_X, MAX_X, MIN_X_RATIO).
//
// port of UniPoolPairLiquidate._gateAdmitsTick.
func gateAdmitsTick(gate *gateContext, effects *liquidationEffects, td *TickData) bool {
	decrease, absorbs := absorbsTick(gate, effects, td)
	if !absorbs {
		return false
	}
	borrowedAfter := fp.Sub(&gate.BaseBorrowed, &decrease)
	collateralAfter := fp.Add(&gate.BaseCollateral, &effects.IncreaseCollateralReserve)
	collateralAfter = fp.Add(&collateralAfter, &td.Collateral)
	amount0, amount1 := &collateralAfter, &borrowedAfter
	if gate.IsToken0 {
		amount0, amount1 = &borrowedAfter, &collateralAfter
	}
	value0 := fp.Mul(amount0, &gate.Precision0)
	value1 := fp.Mul(amount1, &gate.Precision1)
	value1 = fp.FullMulDiv(&value1, &gate.PriceScale, fp.WAD)
	hi, lo := &value1, &value0
	if !value0.Lt(&value1) {
		hi, lo = &value0, &value1
	}
	if hi.Lt(curve.MinX) || hi.Gt(curve.MaxX) {
		return false
	}
	ratio := fp.FullMulDiv(lo, fp.WAD, hi)
	return !ratio.Lt(curve.MinXRatio)
}

// absorbsTick is the gate's absorption stage: whether the walk-entry reserve covers the admitted prefix's projected
// write-down with this tick (principal, dead interest where a senior book carries it, and the front write-off). On
// admission it credits the gate with the tick's dead interest and scaled debt; decrease is the projected reserve
// decrease through this tick.
//
// port of UniPoolPairLiquidate._absorbsTick.
func absorbsTick(gate *gateContext, effects *liquidationEffects, td *TickData) (decrease uint256.Int, absorbs bool) {
	var dead uint256.Int
	if gate.SeniorBook {
		dead = fp.FullMulDivUp(&td.ScaledDebt, &gate.Basis.Multiplier, fp.RAY)
		dead = fp.ZeroFloorSub(&dead, &td.Amount)
	}
	principalRemoved := fp.Add(&effects.DecreaseBorrowedReserve, &td.Amount)
	decrease = fp.Add(&principalRemoved, &gate.ConsumedDead)
	decrease = fp.Add(&decrease, &dead)
	scaledDebtRemoved := fp.Add(&gate.ConsumedScaledDebt, &td.ScaledDebt)
	frontLoss := projectedFrontLoss(gate, &principalRemoved, &scaledDebtRemoved)
	if total := fp.Add(&decrease, &frontLoss); total.Gt(&gate.BaseBorrowed) {
		return zero, false
	}
	gate.ConsumedDead = fp.Add(&gate.ConsumedDead, &dead)
	gate.ConsumedScaledDebt = fp.Add(&gate.ConsumedScaledDebt, &td.ScaledDebt)
	decrease = fp.Add(&decrease, &frontLoss)
	return decrease, true
}

// projectedFrontLoss is the front a write-down would realize as a junior loss when the walk stops with this tick
// admitted, priced off the walk-entry basis and its entry cut.
//
// port of UniPoolPairLiquidate._projectedFrontLoss.
func projectedFrontLoss(gate *gateContext, principalRemoved, scaledDebtRemoved *uint256.Int) uint256.Int {
	b := &gate.Basis
	if b.Front.IsZero() {
		return zero
	}
	scaledBorrowAfter := fp.ZeroFloorSub(&b.ScaledBorrow, scaledDebtRemoved)
	totalBorrowedAfter := fp.ZeroFloorSub(&b.TotalBorrowed, principalRemoved)
	debtAfter := supplyindex.AggregateDebt(&scaledBorrowAfter, &b.Multiplier)
	surviving := survivingSupplierInterest(&debtAfter, &totalBorrowedAfter, &b.InterestCut)
	retainable := retainableFront(&surviving, &scaledBorrowAfter, &b.Multiplier, &totalBorrowedAfter, &b.InterestCut,
		&b.InterestCutFraction)
	return fp.ZeroFloorSub(&b.Front, &retainable)
}

// liquidateTicksLoop is the exec walk's per-tick loop: from startTick up to currentTick it settles each populated
// tick the gate admits, stopping at the budget (checked only once a due tick is in hand, the first always processed)
// or at the gate's refusal, either of which parks the side; then it folds the walk into result.
//
// port of UniPoolPairLiquidate._liquidateTicksLoop.
func (x *call) liquidateTicksLoop(side uint8, gate *gateContext, maxIter *uint256.Int, currentTick, startTick int32,
	effects *liquidationEffects, result *liquidationResult) (lastLiquidatedTick int32) {
	lastLiquidatedTick = maxInt24
	parked := false
	var iterations uint256.Int
	iTick := startTick
	grid := &x.s.Loans[side]
	floorIndex := tickmath.BitmapIndex(currentTick)
	for {
		index := findLastSet(grid, tickmath.BitmapIndex(iTick), floorIndex)
		if index == bitmapNotFound {
			break
		}
		iTick = tickmath.TickFromIndex(index)
		if !iterations.IsZero() && !iterations.Lt(maxIter) {
			parked = true
			break
		}
		if !x.processTickLiquidation(side, gate, iTick, index, effects) {
			parked = true
			break
		}
		lastLiquidatedTick = iTick
		// iterations.rawAdd(1): unchecked
		iterations.AddUint64(&iterations, 1)
	}
	if parked {
		if gate.IsToken0 {
			result.Parked0 = true
		} else {
			result.Parked1 = true
		}
	}
	updateStateAndResult(gate.IsToken0, &iterations, effects, result)
	return lastLiquidatedTick
}

// computeStableLiquidation is the view twin of liquidateUntilStable's walk on result (seeded with the storage
// reserves): one pass at the entry thresholds, then further passes re-priced at the previous pass's projected
// reserves while a pass previews a tick and both bounds hold, the park flags as the door sets them.
//
// port of UniPoolPairLiquidate._computeStableLiquidation.
func (x *call) computeStableLiquidation(maxIter *uint256.Int, state *updatedState, result *liquidationResult,
	entry entryTicks) (pass previewPass) {
	pass = x.seedPreview(state)
	x.computePreviewPass(maxIter, entry, result, &pass)
	if pass.Last0 == maxInt24 && pass.Last1 == maxInt24 {
		return pass
	}
	spent := fp.Add(&result.LiquidatedTicks0, &result.LiquidatedTicks1)
	if !spent.Lt(maxIter) {
		result.Parked0, result.Parked1 = true, true
		return pass
	}
	idle := false
	for p := 1; p < preambleLiquidationPasses; p++ {
		admitted := spent
		result.Parked0, result.Parked1 = false, false
		left := fp.Sub(maxIter, &spent)
		x.computePreviewPass(&left, x.rebasedEntryTicks(state, result, &pass, p == 1), result, &pass)
		spent = fp.Add(&result.LiquidatedTicks0, &result.LiquidatedTicks1)
		if spent.Eq(&admitted) {
			idle = true
			break
		}
		if !spent.Lt(maxIter) {
			break
		}
	}
	if !idle {
		pass.Solves.Settled = x.parkTicksDue(state, result, pass.Last0, pass.Last1)
	}
	return pass
}

// rebasedEntryTicks are a re-based pass's thresholds at result's reserves; the solve they priced off is recorded as
// the plan's latest, and on the first re-based pass the thresholds and their reserves too.
//
// port of UniPoolPairLiquidate._rebasedEntryTicks.
func (x *call) rebasedEntryTicks(state *updatedState, result *liquidationResult, pass *previewPass, first bool) (
	entry entryTicks) {
	entry, pass.Solves.Settled = x.entryTicks(state, result)
	if first {
		pass.Solves.Rebased = entry
		pass.Solves.RebasedReserve0, pass.Solves.RebasedReserve1 = result.Reserve0, result.Reserve1
	}
	return entry
}

// computeSinglePass is the view twin of the keeper's single pass on result (seeded with the storage reserves).
//
// port of UniPoolPairLiquidate._computeSinglePass.
func (x *call) computeSinglePass(maxIter *uint256.Int, state *updatedState, result *liquidationResult,
	entry entryTicks) (pass previewPass) {
	pass = x.seedPreview(state)
	x.computePreviewPass(maxIter, entry, result, &pass)
	return pass
}

// seedPreview is both sides' projections seeded on the state the accrual leaves, each walk starting at its
// lowestTick.
//
// port of UniPoolPairLiquidate._seedPreview.
func (x *call) seedPreview(state *updatedState) (pass previewPass) {
	pass.P0 = x.seedProjection(0, &state.InterestMultiplier0)
	pass.P1 = x.seedProjection(1, &state.InterestMultiplier1)
	pass.Last0, pass.Last1 = maxInt24, maxInt24
	return pass
}

// computePreviewPass is one previewed pass: both walks, then the commit's twin.
//
// port of UniPoolPairLiquidate._computePreviewPass.
func (x *call) computePreviewPass(maxIter *uint256.Int, entry entryTicks, result *liquidationResult, pass *previewPass) {
	effects0, effects1 := x.computePreviewWalks(maxIter, entry, result, pass)
	previewCommit(result, pass, &effects0, &effects1)
}

// computePreviewWalks are one pass's two walks. An armed walk never steps through an unpriceable commit: once armed
// work was previewed, a pass whose thresholds both priced unarmed marks the walk as leaving the domain and previews
// nothing. A side previewing nothing carries its resume point.
//
// port of UniPoolPairLiquidate._computePreviewWalks.
func (x *call) computePreviewWalks(maxIter *uint256.Int, entry entryTicks, result *liquidationResult,
	pass *previewPass) (effects0, effects1 liquidationEffects) {
	if pass.ArmedWork && !entry.Priced0 && !entry.Priced1 {
		pass.LeftDomain = true
		pass.Liq0, pass.Liq1 = false, false
		return effects0, effects1
	}
	var last0, last1 int32
	last0, effects0 = x.computeLiquidation(true, maxIter, entry.Tick0, entry.Priced0, result, pass)
	last1, effects1 = x.computeLiquidation(false, maxIter, entry.Tick1, entry.Priced1, result, pass)
	pass.Liq0 = last0 != maxInt24
	pass.Liq1 = last1 != maxInt24
	if pass.Liq0 {
		pass.Last0 = last0
	}
	if pass.Liq1 {
		pass.Last1 = last1
	}
	if (entry.Priced0 && pass.Liq0) || (entry.Priced1 && pass.Liq1) {
		pass.ArmedWork = true
	}
	return effects0, effects1
}

// previewCommit is the view twin of the commit's phases 2 and 3: both sides' settle and seizure credits, then both
// junior write-downs, on the previewed reserves and the carried projections; the front write-offs land in result.
//
// port of UniPoolPairLiquidate._previewCommit.
func previewCommit(result *liquidationResult, pass *previewPass, effects0, effects1 *liquidationEffects) {
	liq0 := pass.Liq0
	liq1 := pass.Liq1
	var debtBefore0, debtBefore1 uint256.Int
	if liq0 {
		debtBefore0 = supplyindex.AggregateDebt(&pass.P0.ScaledBorrow, &pass.P0.InterestMultiplier)
	}
	if liq1 {
		debtBefore1 = supplyindex.AggregateDebt(&pass.P1.ScaledBorrow, &pass.P1.InterestMultiplier)
	}
	if liq0 {
		projectSettledSide(&pass.P0, effects0)
		projectSeizedCollateral(&pass.P1, effects0)
	}
	if liq1 {
		projectSettledSide(&pass.P1, effects1)
		projectSeizedCollateral(&pass.P0, effects1)
	}
	var frontLoss uint256.Int
	if liq0 {
		result.Reserve0, frontLoss = previewWriteDown(&pass.P0, &result.Reserve0, &debtBefore0,
			&effects0.DecreaseBorrowedReserve)
		result.FrontLoss0 = add128(&result.FrontLoss0, &frontLoss)
	}
	if liq1 {
		result.Reserve1, frontLoss = previewWriteDown(&pass.P1, &result.Reserve1, &debtBefore1,
			&effects1.DecreaseBorrowedReserve)
		result.FrontLoss1 = add128(&result.FrontLoss1, &frontLoss)
	}
}

// seedProjection is one side's projection on the state the accrual leaves at interestMultiplier: the previewed
// supply index and cut, the residual scaled debt a multiplier reset wipes, the accrual's reserve credit folded in,
// the positive front only.
//
// port of UniPoolPairLiquidate._seedProjection.
func (x *call) seedProjection(side uint8, interestMultiplier *uint256.Int) (p sideProjection) {
	t := &x.s.Token[side]
	var reserveCredit, reserveCreditFraction uint256.Int
	p.SupplyIndex, p.UnrealizedInterestCut, p.InterestCutFraction, reserveCredit, reserveCreditFraction =
		x.previewSupplyAccrual(side, interestMultiplier)
	if !interestMultiplier.Lt(&t.InterestMultiplier) {
		p.ScaledBorrow = t.ScaledBorrow
	}
	p.TotalBorrowed = t.TotalBorrowed
	p.ReserveShares = t.ReserveShares
	p.TotalSupplyShares = t.TotalSupplyShares
	if t.FrontedYield.Sign() > 0 {
		p.FrontedYield = t.FrontedYield
	}
	p.ReserveDust = t.ReserveDust
	p.ReserveDustFraction = t.ReserveDustFraction
	// reserveCredit | reserveCreditFraction != 0
	if !reserveCredit.IsZero() || !reserveCreditFraction.IsZero() {
		var shares uint256.Int
		shares, p.ReserveDust, p.ReserveDustFraction = supplyindex.FoldReserveInflow(&reserveCredit,
			&reserveCreditFraction, &p.ReserveDust, &p.ReserveDustFraction, &p.SupplyIndex)
		p.ReserveShares = fp.Add(&p.ReserveShares, &shares)
		p.TotalSupplyShares = fp.Add(&p.TotalSupplyShares, &shares)
	}
	p.InterestMultiplier = *interestMultiplier
	p.LentCollatTotal = t.LentCollatTotal
	senior := fp.Add(&t.SupplyBalance, &t.LentOrderTotal)
	p.SeniorPrincipal = fp.Add(&senior, &p.LentCollatTotal)
	return p
}

// projectSettledSide is the view twin of the walk's and the commit's debt legs on the borrowed side.
//
// port of UniPoolPairLiquidate._projectSettledSide.
func projectSettledSide(p *sideProjection, effects *liquidationEffects) {
	p.ScaledBorrow = fp.ZeroFloorSub(&p.ScaledBorrow, &effects.ScaledDebtRemoved)
	p.TotalBorrowed = fp.ZeroFloorSub(&p.TotalBorrowed, &effects.DecreaseBorrowedReserve)
}

// projectSeizedCollateral is the view twin of the seizure credit's share legs on the collateral side: the non-lent
// seizure and the lent shares' unrepresented remainder folded in, the lent shares re-homed, the lent principal out
// of the senior book.
//
// port of UniPoolPairLiquidate._projectSeizedCollateral.
func projectSeizedCollateral(p *sideProjection, effects *liquidationEffects) {
	nonLentSeized := fp.ZeroFloorSub(&effects.IncreaseCollateralReserve, &effects.IncreaseLentCollateralReserve)
	unrepresented, unrepresentedFraction := supplyindex.Unrepresented(&effects.IncreaseLentCollateralReserve,
		&effects.SeizedCollateralShares, &p.SupplyIndex)
	amount := fp.Add(&nonLentSeized, &unrepresented)
	var shares uint256.Int
	shares, p.ReserveDust, p.ReserveDustFraction = supplyindex.FoldReserveInflow(&amount, &unrepresentedFraction,
		&p.ReserveDust, &p.ReserveDustFraction, &p.SupplyIndex)
	rehomed := fp.Add(&shares, &effects.SeizedCollateralShares)
	p.ReserveShares = fp.Add(&p.ReserveShares, &rehomed)
	p.TotalSupplyShares = fp.Add(&p.TotalSupplyShares, &shares)
	lentAfter := fp.ZeroFloorSub(&p.LentCollatTotal, &effects.IncreaseLentCollateralReserve)
	seized := fp.Sub(&p.LentCollatTotal, &lentAfter)
	p.SeniorPrincipal = fp.Sub(&p.SeniorPrincipal, &seized)
	p.LentCollatTotal = lentAfter
}

// previewWriteDown is the view twin of the commit's junior write-down: the reserve after the dead-interest charge,
// the front write-off and the claim cap, and the front written off; it settles the projection's cut, shares, dust
// and front for the next pass.
//
// port of UniPoolPairLiquidate._previewWriteDown.
func previewWriteDown(p *sideProjection, reserve, debtBefore, principalRemoved *uint256.Int) (reserve_,
	frontLoss uint256.Int) {
	pricingReserve, surviving, loss := previewCharge(p, reserve, debtBefore, principalRemoved)
	retainable := projectedRetainableFront(p, &surviving)
	frontedAfter := fp.Min(&p.FrontedYield, &retainable)
	written := fp.Sub(&p.FrontedYield, &frontedAfter)
	frontLoss = fp.ToUint128(&written)
	afterFront := fp.ZeroFloorSub(&pricingReserve, &frontLoss)
	capped := projectJuniorLoss(p, &afterFront, &loss)
	reserve_ = fp.ToUint128(&capped)
	moved := fp.Sub(reserve, &reserve_)
	moved = fp.ZeroFloorSub(&moved, &frontLoss)
	p.FrontedYield = fp.ZeroFloorSub(&frontedAfter, &moved)
	return reserve_, frontLoss
}

// projectedRetainableFront is retainableFront off a side projection.
//
// port of UniPoolPairLiquidate._projectedRetainableFront.
func projectedRetainableFront(p *sideProjection, surviving *uint256.Int) uint256.Int {
	return retainableFront(surviving, &p.ScaledBorrow, &p.InterestMultiplier, &p.TotalBorrowed,
		&p.UnrealizedInterestCut, &p.InterestCutFraction)
}

// previewCharge is the cut settle, the dead-interest charge and the pass loss of previewWriteDown, in the order the
// commit applies them; it writes the projection's surviving cut.
//
// port of UniPoolPairLiquidate._previewCharge.
func previewCharge(p *sideProjection, reserve, debtBefore, principalRemoved *uint256.Int) (pricingReserve,
	surviving, loss uint256.Int) {
	debtAfter := supplyindex.AggregateDebt(&p.ScaledBorrow, &p.InterestMultiplier)
	cutAfter, deadCut := splitPassCut(&p.UnrealizedInterestCut, &debtAfter, debtBefore, &p.TotalBorrowed,
		principalRemoved)
	p.UnrealizedInterestCut = cutAfter
	surviving = survivingSupplierInterest(&debtAfter, &p.TotalBorrowed, &cutAfter)
	charge := projectedCharge(p, debtBefore, &debtAfter, principalRemoved, &deadCut, &surviving)
	pricingReserve = fp.ZeroFloorSub(reserve, &charge)
	loss = passLoss(debtBefore, &debtAfter, &p.TotalBorrowed, principalRemoved, &deadCut)
	return pricingReserve, surviving, loss
}

// projectedCharge is the commit's dead-interest charge off a side projection: the senior dead slice, capped at the
// senior growth it still holds.
//
// port of UniPoolPairLiquidate._projectedCharge.
func projectedCharge(p *sideProjection, debtBefore, debtAfter, principalRemoved, deadCut,
	surviving *uint256.Int) uint256.Int {
	retainable := projectedRetainableFront(p, surviving)
	frontLoss := fp.ZeroFloorSub(&p.FrontedYield, &retainable)
	charge := deadSupplierCharge(debtBefore, debtAfter, principalRemoved, &p.ReserveShares, &p.TotalSupplyShares,
		deadCut, &frontLoss)
	growth := seniorGrowth(&p.ReserveShares, &p.TotalSupplyShares, &p.SupplyIndex, &p.SeniorPrincipal)
	return fp.Min(&charge, &growth)
}

// projectJuniorLoss is the share and dust legs of previewWriteDown: the junior loss applied to the projection, and
// the reserve capped at the post-loss claim.
//
// port of UniPoolPairLiquidate._projectJuniorLoss.
func projectJuniorLoss(p *sideProjection, pricingReserve, loss *uint256.Int) uint256.Int {
	absorbed, dust, fraction, capped := juniorLoss(&p.ReserveShares, &p.TotalSupplyShares, &p.ReserveDust,
		&p.ReserveDustFraction, pricingReserve, loss, &p.SupplyIndex)
	p.ReserveDust, p.ReserveDustFraction = dust, fraction
	p.ReserveShares = fp.Sub(&p.ReserveShares, &absorbed)
	p.TotalSupplyShares = fp.Sub(&p.TotalSupplyShares, &absorbed)
	return capped
}

// resumeTick is a side's next walk start: its lowestTick until it has previewed a tick, then past the last one.
//
// port of UniPoolPairLiquidate._resumeTick.
func (x *call) resumeTick(side uint8, lastTick int32) int32 {
	if lastTick == maxInt24 {
		return x.s.Token[side].LowestTick
	}
	// lastTick + 1, a checked int24 addition
	if lastTick >= maxInt24 {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	return lastTick + 1
}

// parkTicksDue parks each side whose next walk from past last0/last1, priced at result's reserves, finds a due
// tick; it returns the solve the thresholds priced off.
//
// port of UniPoolPairLiquidate._parkTicksDue.
func (x *call) parkTicksDue(state *updatedState, result *liquidationResult, last0, last1 int32) curveSolve {
	entry, solve := x.entryTicks(state, result)
	if x.tickDue(0, x.resumeTick(0, last0), entry.Tick0) {
		result.Parked0 = true
	}
	if x.tickDue(1, x.resumeTick(1, last1), entry.Tick1) {
		result.Parked1 = true
	}
	return solve
}

// tickDue is whether the side's first populated loan tick at or above startTick sits at or below currentTick.
//
// port of UniPoolPairLiquidate._tickDue.
func (x *call) tickDue(side uint8, startTick, currentTick int32) bool {
	if !x.hasLoans(side) || startTick > currentTick {
		return false
	}
	return findLastSet(&x.s.Loans[side], tickmath.BitmapIndex(startTick), tickmath.BitmapIndex(currentTick)) !=
		bitmapNotFound
}

// computeLiquidation is the view twin of processLiquidation: one side's previewed walk from its resume point, its
// last previewed tick (int24.max when none) and its effects.
//
// port of UniPoolPairLiquidate._computeLiquidation.
func (x *call) computeLiquidation(isToken0 bool, maxIter *uint256.Int, currentTick int32, armed bool,
	result *liquidationResult, pass *previewPass) (lastTick int32, effects liquidationEffects) {
	lastTick = maxInt24
	side := sideOf(isToken0)
	if !x.hasLoans(side) {
		return lastTick, effects
	}
	last := pass.Last1
	if isToken0 {
		last = pass.Last0
	}
	iTick := x.resumeTick(side, last)
	if iTick > currentTick {
		return lastTick, effects
	}
	basis := projectedGateBasis(pass, isToken0)
	gate := x.buildGateContext(isToken0, armed, result, &basis)
	lastTick = x.computeTicksLoop(side, &gate, maxIter, currentTick, iTick, &effects, result)
	return lastTick, effects
}

// computeTicksLoop is the view twin of liquidateTicksLoop, stop for stop; the walk leaves the bitmap untouched, so
// it steps past each previewed tick.
//
// port of UniPoolPairLiquidate._computeTicksLoop.
func (x *call) computeTicksLoop(side uint8, gate *gateContext, maxIter *uint256.Int, currentTick, startTick int32,
	effects *liquidationEffects, result *liquidationResult) (lastTick int32) {
	lastTick = maxInt24
	parked := false
	var iterations uint256.Int
	iTick := startTick
	grid := &x.s.Loans[side]
	floorIndex := tickmath.BitmapIndex(currentTick)
	for {
		index := findLastSet(grid, tickmath.BitmapIndex(iTick), floorIndex)
		if index == bitmapNotFound {
			break
		}
		iTick = tickmath.TickFromIndex(index)
		if !iterations.IsZero() && !iterations.Lt(maxIter) {
			parked = true
			break
		}
		if !x.computeTickLiquidation(side, gate, iTick, effects) {
			parked = true
			break
		}
		lastTick = iTick
		// unchecked { iterations++; iTick++; }: both wrap
		iterations.AddUint64(&iterations, 1)
		iTick = wrapInt24(iTick + 1)
	}
	if parked {
		if gate.IsToken0 {
			result.Parked0 = true
		} else {
			result.Parked1 = true
		}
	}
	updateStateAndResult(gate.IsToken0, &iterations, effects, result)
	return lastTick
}

// outOfRatioTicks are a drained curve's thresholds: each loan-holding side's orientation sentinel, int24.min for a
// side without loans.
//
// port of UniPoolPairLiquidate._outOfRatioTicks.
func (x *call) outOfRatioTicks(result *liquidationResult, loans0, loans1 bool) (tick0, tick1 int32) {
	tick0, tick1 = minInt24, minInt24
	if loans0 {
		tick0 = x.outOfRatioOrientationTick(true, result)
	}
	if loans1 {
		tick1 = x.outOfRatioOrientationTick(false, result)
	}
	return tick0, tick1
}

// outOfRatioOrientationTick is int24.max (sweep all) when the borrowed side is the smaller one in value units at
// result's reserves, else int24.min (skip).
//
// port of UniPoolPairLiquidate._outOfRatioOrientationTick.
func (x *call) outOfRatioOrientationTick(isToken0 bool, result *liquidationResult) int32 {
	p := &x.s.Pair
	precision0, precision1 := word(p.Precision0), word(p.Precision1)
	value0 := fp.Mul(&result.Reserve0, &precision0)
	value1 := fp.Mul(&result.Reserve1, &precision1)
	value1 = fp.FullMulDiv(&value1, &p.PriceScale, fp.WAD)
	valueBorrowed, valueCollateral := &value1, &value0
	if isToken0 {
		valueBorrowed, valueCollateral = &value0, &value1
	}
	if valueBorrowed.Lt(valueCollateral) {
		return maxInt24
	}
	return minInt24
}

// updateStateAndResult folds one side's walk into result: the totals, the borrowed reserve clamped at zero, the
// collateral reserve credited (checked), the tick and position counts.
//
// port of UniPoolPairLiquidate._updateStateAndResult.
func updateStateAndResult(isToken0 bool, liquidatedTicks *uint256.Int, effects *liquidationEffects,
	result *liquidationResult) {
	if isToken0 {
		result.TotalAmount0 = add128(&result.TotalAmount0, &effects.DecreaseBorrowedReserve)
		result.TotalCollateral1 = add128(&result.TotalCollateral1, &effects.IncreaseCollateralReserve)
		result.TotalLentCollateral1 = add128(&result.TotalLentCollateral1, &effects.IncreaseLentCollateralReserve)
		result.CollateralShares1 = add128(&result.CollateralShares1, &effects.SeizedCollateralShares)
		// uint128(uint256(result.reserve0).zeroFloorSub(effects.decreaseBorrowedReserve))
		clamped := fp.ZeroFloorSub(&result.Reserve0, &effects.DecreaseBorrowedReserve)
		result.Reserve0 = low128(&clamped)
		result.Reserve1 = add128(&result.Reserve1, &effects.IncreaseCollateralReserve)
		result.LiquidatedTicks0 = fp.Add(&result.LiquidatedTicks0, liquidatedTicks)
		result.TotalPositions0 = fp.Add(&result.TotalPositions0, &effects.TotalLoans)
		return
	}
	result.TotalAmount1 = add128(&result.TotalAmount1, &effects.DecreaseBorrowedReserve)
	result.TotalCollateral0 = add128(&result.TotalCollateral0, &effects.IncreaseCollateralReserve)
	result.TotalLentCollateral0 = add128(&result.TotalLentCollateral0, &effects.IncreaseLentCollateralReserve)
	result.CollateralShares0 = add128(&result.CollateralShares0, &effects.SeizedCollateralShares)
	clamped := fp.ZeroFloorSub(&result.Reserve1, &effects.DecreaseBorrowedReserve)
	result.Reserve1 = low128(&clamped)
	result.Reserve0 = add128(&result.Reserve0, &effects.IncreaseCollateralReserve)
	result.LiquidatedTicks1 = fp.Add(&result.LiquidatedTicks1, liquidatedTicks)
	result.TotalPositions1 = fp.Add(&result.TotalPositions1, &effects.TotalLoans)
}

// computeTickLiquidation accumulates one tick's effects once the gate admits it (the view twin of
// processTickLiquidation); a refused tick adds nothing.
//
// port of UniPoolPairLiquidate._computeTickLiquidation.
func (x *call) computeTickLiquidation(side uint8, gate *gateContext, tick int32, effects *liquidationEffects) bool {
	td := x.s.Loans[side].dataAt(tick)
	if gate.Armed && !gateAdmitsTick(gate, effects, &td) {
		return false
	}
	accumulateTick(effects, &td)
	effects.ScaledDebtRemoved = fp.Add(&effects.ScaledDebtRemoved, &td.ScaledDebt)
	return true
}

// processTickLiquidation settles one tick once the gate admits it: its version bumped (its TickData orphaned, the
// new version's empty), its bit cleared, its effects accumulated and its scaled debt and phantom fee settled on the
// walk's running ledger. A refused tick stays untouched.
//
// port of UniPoolPairLiquidate._processTickLiquidation.
func (x *call) processTickLiquidation(side uint8, gate *gateContext, tick int32, index uint64,
	effects *liquidationEffects) bool {
	g := &x.s.Loans[side]
	i, ok := g.find(tick)
	if !ok {
		// a tick the bitmap search returned is Populated, so the grid holds it
		panic("unipoolv3: a populated loan tick is missing from the grid")
	}
	td := g.Ticks[i].Data
	if gate.Armed && !gateAdmitsTick(gate, effects, &td) {
		return false
	}
	// token.tickVersion[tick] = tickVersion + 1: a uint232, which the state holds as a uint64 (a loader refuses one
	// past 2^64); the TickData keyed by the new version was never written
	if g.Ticks[i].Version == ^uint64(0) {
		panic("unipoolv3: a loan tick version past 2^64 - 1 leaves the state model")
	}
	g.Ticks[i].Version++
	g.Ticks[i].Data = TickData{}
	bitmapUnset(g, index)
	accumulateTick(effects, &td)
	// the returned protocol-fee write-off is the LiquidatedTick event's (not modelled)
	settleTickLedger(&td.ScaledDebt, effects)
	return true
}

// accumulateTick is the effects accumulation processTickLiquidation and computeTickLiquidation share, checked as
// their `+=` are: the loan count (uint256), the principal, the collateral, its lent subset and the lent shares
// (uint128 each).
func accumulateTick(effects *liquidationEffects, td *TickData) {
	loans := word(td.Loans)
	effects.TotalLoans = fp.Add(&effects.TotalLoans, &loans)
	effects.DecreaseBorrowedReserve = add128(&effects.DecreaseBorrowedReserve, &td.Amount)
	effects.IncreaseCollateralReserve = add128(&effects.IncreaseCollateralReserve, &td.Collateral)
	effects.IncreaseLentCollateralReserve = add128(&effects.IncreaseLentCollateralReserve, &td.LentCollateral)
	effects.SeizedCollateralShares = add128(&effects.SeizedCollateralShares, &td.CollateralShares)
}

// settleTickLedger removes the tick's exact scaled debt from the walk's running scaledBorrow and writes off its
// share of the phantom fee cut: the pot is netted to the pre-pass realized floor plus the cut the surviving unpaid
// interest still carries, never above what it holds. It returns the pot's decrement.
//
// port of UniPoolPairLiquidate._settleTickLedger.
func settleTickLedger(tickScaledDebt *uint256.Int, effects *liquidationEffects) (protocolFeeWriteOff uint256.Int) {
	scaledBorrowAfter := fp.ZeroFloorSub(&effects.ScaledBorrow, tickScaledDebt)
	effects.ScaledBorrow = scaledBorrowAfter
	totalBorrowedAfter := fp.ZeroFloorSub(&effects.TotalBorrowedBefore, &effects.DecreaseBorrowedReserve)
	debtAfter := supplyindex.AggregateDebt(&scaledBorrowAfter, &effects.InterestMultiplier)
	unpaidInterestAfter := fp.ZeroFloorSub(&debtAfter, &totalBorrowedAfter)
	var unrealizedCutAfter uint256.Int
	if !totalBorrowedAfter.IsZero() {
		unrealizedCutAfter = supplyindex.SurvivingInterestCut(&effects.UnrealizedCutBefore, &effects.UnpaidBefore,
			&unpaidInterestAfter)
	}
	feeBefore := effects.ProtocolFeesAccumulated
	floor := fp.Add(&effects.RealizedFeeBefore, &unrealizedCutAfter)
	kept := fp.Min(&feeBefore, &floor)
	effects.ProtocolFeesAccumulated = low128(&kept)
	return fp.Sub(&feeBefore, &effects.ProtocolFeesAccumulated)
}

// writeWalkLedger stores the walk's running ledger once, at its end: the borrowed side's scaledBorrow and fee pot,
// and the collateral side's escrow release, clamped at zero.
//
// port of UniPoolPairLiquidate._writeWalkLedger.
func (x *call) writeWalkLedger(side, collateralSide uint8, effects *liquidationEffects) {
	t := &x.s.Token[side]
	t.ScaledBorrow = effects.ScaledBorrow
	t.ProtocolFeesAccumulated = effects.ProtocolFeesAccumulated
	c := &x.s.Token[collateralSide]
	released := fp.ZeroFloorSub(&c.CollateralBalance, &effects.IncreaseCollateralReserve)
	c.CollateralBalance = low128(&released)
}

// find is the position of tick in the ascending loan grid and whether the grid holds it.
func (g *LoanGrid) find(tick int32) (int, bool) {
	lo, hi := 0, len(g.Ticks)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if g.Ticks[mid].Tick < tick {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, lo < len(g.Ticks) && g.Ticks[lo].Tick == tick
}

// dataAt is token.tick[_calcTickId(tick, token.tickVersion[tick])]: the tick's TickData at its current version, zero
// for a tick the grid does not hold.
func (g *LoanGrid) dataAt(tick int32) TickData {
	if i, ok := g.find(tick); ok {
		return g.Ticks[i].Data
	}
	return TickData{}
}

// add128 is Solidity's checked `a + b` on two uint128 operands: Panic(0x11) past type(uint128).max.
func add128(a, b *uint256.Int) uint256.Int {
	var z uint256.Int
	z.Add(a, b)
	if z[2] != 0 || z[3] != 0 {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	return z
}

// low128 is the explicit `uint128(x)`: the low 128 bits.
func low128(x *uint256.Int) uint256.Int {
	z := *x
	z[2], z[3] = 0, 0
	return z
}

// low96 is the explicit `uint96(x)`: the low 96 bits.
func low96(x *uint256.Int) uint256.Int {
	z := *x
	z[1] &= 1<<32 - 1
	z[2], z[3] = 0, 0
	return z
}

// signExtend128 is the explicit `int128(x)` of an int256 or uint128 word: its low 128 bits, sign-extended to the
// int256 word the state holds an int128 in.
func signExtend128(x *uint256.Int) uint256.Int {
	z := *x
	if z[1]>>63 == 1 {
		z[2], z[3] = ^uint64(0), ^uint64(0)
	} else {
		z[2], z[3] = 0, 0
	}
	return z
}

// wrapInt24 is an int24 result of unchecked arithmetic: the low 24 bits, sign-extended.
func wrapInt24(v int32) int32 {
	return v << 8 >> 8
}
