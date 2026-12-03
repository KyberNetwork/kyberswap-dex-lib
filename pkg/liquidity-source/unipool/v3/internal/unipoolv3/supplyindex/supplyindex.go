// Package supplyindex is the exact port of UniPoolPairSupplyIndex, the pure lending-ledger math of a token side:
// share ↔ underlying at the supply index, the pricing reserve's value and its folds, the accrual step and its lend
// cap, the aggregate debt, the protocol's interest cut and fee reserve, the supplier-net unpaid interest.
//
// It ports the three functions the wall sweep reaches and the eleven
// the swap preamble reaches. _toShares, _priceOfShares, _sharesToBurnFor, _scaledDebt,
// _cashedInterestCut, _lpMintBasis, _claim, _principal and _decomposeClaim serve the other doors (mint, burn,
// borrow, repay, lend, supply): no swap reaches them, and they are not ported. Every function names its Solidity
// counterpart in the deployed implementation and keeps its operation order, its rounding and its reverts
// (FullMulDivFailed, SafeCastLib.Overflow, Panic(0x11), Panic(0x12)).
//
// Proof: the unit vectors of UniPoolPairSupplyIndex (TestUnitVectors),
// computed by the pinned sources compiled by forge.
package supplyindex

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// ToUnderlying is shares·L/RAY rounded down: the underlying supply shares redeem for at index L.
//
// port of UniPoolPairSupplyIndex._toUnderlying.
func ToUnderlying(shares, l *uint256.Int) uint256.Int {
	return fixedpoint.FullMulDiv(shares, l, fixedpoint.RAY)
}

// RealizedFeeReserve is the physically present fee pot: protocolFeesAccumulated − unrealizedInterestCut, floored
// at zero.
//
// port of UniPoolPairSupplyIndex._realizedFeeReserve.
func RealizedFeeReserve(protocolFeesAccumulated, unrealizedInterestCut *uint256.Int) uint256.Int {
	return fixedpoint.ZeroFloorSub(protocolFeesAccumulated, unrealizedInterestCut)
}

// SupplierUnpaidInterest is the supplier-net outstanding unpaid interest: ⌊scaledBorrow·M/RAY⌋, one less when the
// carried cut fraction outweighs the product's remainder, then less totalBorrowed and unrealizedInterestCut, each
// floored at zero.
//
// port of UniPoolPairSupplyIndex._supplierUnpaidInterest.
func SupplierUnpaidInterest(scaledBorrow, m, totalBorrowed, unrealizedInterestCut, cutFraction *uint256.Int) uint256.Int {
	// aggregate debt DOWN: this value caps the outstanding front
	unpaidInterest := fixedpoint.FullMulDiv(scaledBorrow, m, fixedpoint.RAY)
	// if (cutFraction * (RAY / CUT_FRACTION_SCALE) > mulmod(scaledBorrow, M, RAY)) unpaidInterest -= 1, floored
	carry := fixedpoint.Mul(cutFraction, &rayOverCutFractionScale)
	var rem uint256.Int
	rem.MulMod(scaledBorrow, m, fixedpoint.RAY)
	if carry.Gt(&rem) {
		unpaidInterest = fixedpoint.ZeroFloorSub(&unpaidInterest, &one)
	}
	net := fixedpoint.ZeroFloorSub(&unpaidInterest, totalBorrowed)
	return fixedpoint.ZeroFloorSub(&net, unrealizedInterestCut)
}

// rayOverCutFractionScale is RAY / CUT_FRACTION_SCALE = 1e27 / 1e21, the constant
// expression Solidity folds before the checked product.
var rayOverCutFractionScale = *uint256.NewInt(1_000_000)

// one is the literal 1 of zeroFloorSub(1). Read only.
var one = *uint256.NewInt(1)

// ReserveValue is the reserve's value (reserveShares·L + fraction)/RAY + dust split at the raw unit: the whole raw
// units (the LP basis) and the sub-unit part left under them (RAY, below RAY). Checked arithmetic.
//
// port of UniPoolPairSupplyIndex._reserveValue.
func ReserveValue(reserveShares, l, dust, fraction *uint256.Int) (basis, basisFraction uint256.Int) {
	// L = (L/RAY)·RAY + L%RAY: the value splits without a 512-bit product (checked, outside any unchecked block)
	var lSub, lWhole, q uint256.Int
	lSub.Mod(l, fixedpoint.RAY)
	// subUnit = reserveShares * (L % RAY) + fraction
	subUnit := fixedpoint.Mul(reserveShares, &lSub)
	subUnit = fixedpoint.Add(&subUnit, fraction)
	// basis_ = reserveShares * (L / RAY) + subUnit / RAY + dust
	lWhole.Div(l, fixedpoint.RAY)
	basis = fixedpoint.Mul(reserveShares, &lWhole)
	q.Div(&subUnit, fixedpoint.RAY)
	basis = fixedpoint.Add(&basis, &q)
	basis = fixedpoint.Add(&basis, dust)
	// fraction_ = subUnit % RAY
	basisFraction.Mod(&subUnit, fixedpoint.RAY)
	return basis, basisFraction
}

// FoldReserveInflow folds a pricing-reserve inflow (amount whole units and addedFraction RAY) into shares minted at
// L, rounded down, the rest banked as whole-unit dust and a RAY fraction. SafeCastLib.Overflow when any of amount,
// addedFraction, dust and fraction reaches 2^128; Panic(0x12) when L is zero.
//
// port of UniPoolPairSupplyIndex._foldReserveInflow.
func FoldReserveInflow(amount, addedFraction, dust, fraction, l *uint256.Int) (shares, newDust, newFraction uint256.Int) {
	// if ((amount | addedFraction | dust | fraction) >> 128 != 0) revert SafeCastLib.Overflow()
	if amount[2]|amount[3]|addedFraction[2]|addedFraction[3]|dust[2]|dust[3]|fraction[2]|fraction[3] != 0 {
		revert.Throw(revert.ErrSafeCastOverflow)
	}
	// unchecked: remainderRay = (dust + amount) * RAY + fraction + addedFraction, wrapping (it cannot: four
	// uint128-bounded terms)
	var remainderRay uint256.Int
	remainderRay.Add(dust, amount)
	remainderRay.Mul(&remainderRay, fixedpoint.RAY)
	remainderRay.Add(&remainderRay, fraction)
	remainderRay.Add(&remainderRay, addedFraction)
	// round DOWN: shares_ = remainderRay / L; remainderRay %= L (a division by zero panics inside unchecked too)
	shares = fixedpoint.Div(&remainderRay, l)
	remainderRay = fixedpoint.Mod(&remainderRay, l)
	newDust.Div(&remainderRay, fixedpoint.RAY)
	newFraction.Mod(&remainderRay, fixedpoint.RAY)
	return shares, newDust, newFraction
}

// FoldReserveOutflow is FoldReserveInflow's dual: the banked dust pays first, the rest burns shares rounded up, the
// over-burn banks; every share burns, and nothing stays banked, once the burn passes reserveShares.
//
// port of UniPoolPairSupplyIndex._foldReserveOutflow.
func FoldReserveOutflow(amount, reserveShares, dust, fraction, l *uint256.Int) (shares, newDust, newFraction uint256.Int) {
	if !amount.Gt(dust) {
		// the banked remainder covers the outflow: no share burns (unchecked dust - amount, amount <= dust)
		newDust.Sub(dust, amount)
		return shares, newDust, *fraction
	}
	var deficit, overBurn uint256.Int
	// unchecked: amount > dust
	deficit.Sub(amount, dust)
	// round UP: burn at least the departed whole units the banked dust does not cover
	if deficit[2]|deficit[3] == 0 {
		// unchecked: a uint128 deficit times RAY stays under 2^218, and rem < L
		var deficitRay, rem uint256.Int
		deficitRay.Mul(&deficit, fixedpoint.RAY)
		shares = fixedpoint.Div(&deficitRay, l)
		rem = fixedpoint.Mod(&deficitRay, l)
		if !rem.IsZero() {
			shares.AddUint64(&shares, 1)
			overBurn.Sub(l, &rem)
		}
	} else {
		// a write-down's loss is unbounded: the 512-bit product
		shares = fixedpoint.FullMulDivUp(&deficit, fixedpoint.RAY, l)
		// overBurn = (L - mulmod(deficit, RAY, L)) % L, checked; L is not zero here, FullMulDivUp reverted on it
		var mm uint256.Int
		mm.MulMod(&deficit, fixedpoint.RAY, l)
		overBurn = fixedpoint.Sub(l, &mm)
		overBurn = fixedpoint.Mod(&overBurn, l)
	}
	// unchecked: when the banked fraction fills the rest of a share, the burn rounded up and that share is the one
	// the fraction already paid for
	var remainderRay, room uint256.Int
	room.Sub(l, &overBurn)
	if !fraction.Lt(&room) {
		shares.SubUint64(&shares, 1)
		remainderRay.Sub(fraction, &room)
	} else {
		remainderRay.Add(&overBurn, fraction)
	}
	if shares.Gt(reserveShares) {
		// depletion: the outflow takes the whole value, every share burns
		return *reserveShares, uint256.Int{}, uint256.Int{}
	}
	newDust.Div(&remainderRay, fixedpoint.RAY)
	newFraction.Mod(&remainderRay, fixedpoint.RAY)
	return shares, newDust, newFraction
}

// Unrepresented is what a lent principal carries above its shares' image at L: the whole raw units and the RAY
// fraction of lentPrincipal − shares·L/RAY, (0, 0) when the image covers it.
//
// port of UniPoolPairSupplyIndex._unrepresented.
func Unrepresented(lentPrincipal, shares, l *uint256.Int) (whole, fraction uint256.Int) {
	image, imageFraction := ReserveValue(shares, l, &zero, &zero)
	if !lentPrincipal.Gt(&image) {
		return whole, fraction
	}
	whole = fixedpoint.Sub(lentPrincipal, &image)
	if !imageFraction.IsZero() {
		// the image's sub-unit part comes off the excess: one whole unit borrowed into the fraction (checked)
		whole = fixedpoint.Sub(&whole, &one)
		fraction = fixedpoint.Sub(fixedpoint.RAY, &imageFraction)
	}
	return whole, fraction
}

// AccrueSupplyIndex is one step of borrower interest into the supply index and the protocol's cut: the index after
// the step, the whole units the protocol books, and its carried fraction (below CUT_FRACTION_SCALE). Panic(0x11)
// when mNew < mOld.
//
// port of UniPoolPairSupplyIndex._accrueSupplyIndex.
func AccrueSupplyIndex(l, mOld, mNew, scaledBorrow, totalSupplyShares, protocolInterestFeePips, cutFraction *uint256.Int) (newL, protocolCut, newCutFraction uint256.Int) {
	// reverts on a (forbidden) decrease
	deltaM := fixedpoint.Sub(mNew, mOld)
	if deltaM.IsZero() || scaledBorrow.IsZero() {
		return *l, protocolCut, *cutFraction
	}
	cutMove := fixedpoint.Mul(&deltaM, protocolInterestFeePips)
	// round DOWN at the carry's scale: the whole units of scaledBorrow·ΔM·f/(RAY·PIPS), the sub-unit rest carried
	protocolCut = fixedpoint.FullMulDiv(scaledBorrow, &cutMove, &rayPips)
	// cutFraction_ = cutFraction + mulmod(scaledBorrow, cutMove, RAY * PIPS) / (RAY * PIPS / CUT_FRACTION_SCALE)
	var carried uint256.Int
	carried.MulMod(scaledBorrow, &cutMove, &rayPips)
	carried.Div(&carried, &rayPipsOverCutFractionScale)
	newCutFraction = fixedpoint.Add(cutFraction, &carried)
	// protocolCut_ += cutFraction_ / CUT_FRACTION_SCALE; cutFraction_ %= CUT_FRACTION_SCALE
	var whole uint256.Int
	whole.Div(&newCutFraction, fixedpoint.CutFractionScale)
	protocolCut = fixedpoint.Add(&protocolCut, &whole)
	newCutFraction.Mod(&newCutFraction, fixedpoint.CutFractionScale)
	if totalSupplyShares.IsZero() {
		// zero-supply guard: nobody holds shares, so the index cannot move
		return *l, protocolCut, newCutFraction
	}
	// round DOWN at RAY precision: newL_ = L + scaledBorrow.fullMulDiv(deltaM * (PIPS - fee), PIPS * totalSupplyShares)
	supplierPips := fixedpoint.Sub(fixedpoint.PIPS, protocolInterestFeePips)
	supplierMove := fixedpoint.Mul(&deltaM, &supplierPips)
	denominator := fixedpoint.Mul(fixedpoint.PIPS, totalSupplyShares)
	step := fixedpoint.FullMulDiv(scaledBorrow, &supplierMove, &denominator)
	newL = fixedpoint.Add(l, &step)
	return newL, protocolCut, newCutFraction
}

// CapLentAccrual caps the lent shares' part of an index step at the lend budget: the step after the cap and the
// credit (whole units, RAY fraction) the reserve takes on top of its shares' step; (step, 0, 0) while the lent total
// fits the budget, the step is zero or no reserve share exists.
//
// port of UniPoolPairSupplyIndex._capLentAccrual.
func CapLentAccrual(step, reserveShares, totalSupplyShares, lendBudget, lentTotal *uint256.Int) (lentStep, reserveCredit, reserveCreditFraction uint256.Int) {
	// without a reserve share to credit, the step stays spread over every share
	if !lentTotal.Gt(lendBudget) || step.IsZero() || reserveShares.IsZero() {
		return *step, reserveCredit, reserveCreditFraction
	}
	// round UP: the counted lent shares are never understated
	lent := fixedpoint.ZeroFloorSub(totalSupplyShares, reserveShares)
	counted := fixedpoint.FullMulDivUp(&lent, lendBudget, lentTotal)
	// round DOWN twice: the step of one counted share, then the lent shares' part of it over all of them
	countedShares := fixedpoint.Add(reserveShares, &counted)
	countedStep := fixedpoint.FullMulDiv(step, totalSupplyShares, &countedShares)
	lentStep = fixedpoint.FullMulDiv(&countedStep, lendBudget, lentTotal)
	reserveStep := fixedpoint.Sub(&countedStep, &lentStep)
	// saturates at the reserve fold's uint128 domain
	credit := fixedpoint.FullMulDiv(reserveShares, &reserveStep, fixedpoint.RAY)
	reserveCredit = fixedpoint.Min(&credit, &maxUint128)
	reserveCreditFraction.MulMod(reserveShares, &reserveStep, fixedpoint.RAY)
	return lentStep, reserveCredit, reserveCreditFraction
}

// AggregateDebt is a side's outstanding debt scaledBorrow·M/RAY, rounded up.
//
// port of UniPoolPairSupplyIndex._aggregateDebt.
func AggregateDebt(scaledBorrow, m *uint256.Int) uint256.Int {
	// UP: debt to the pool
	return fixedpoint.FullMulDivUp(scaledBorrow, m, fixedpoint.RAY)
}

// BookInterestCut books one accrual step's protocol cut into the fee pot, saturating at 2^128 − 1: the pot after the
// step, and the tracked cut, which moves by the pot's own growth.
//
// port of UniPoolPairSupplyIndex._bookInterestCut.
func BookInterestCut(protocolFeesAccumulated, unrealizedInterestCut, protocolCut *uint256.Int) (pot, cut uint256.Int) {
	// pot_ = min(protocolFeesAccumulated + protocolCut, type(uint128).max), the sum checked
	sum := fixedpoint.Add(protocolFeesAccumulated, protocolCut)
	pot = fixedpoint.Min(&sum, &maxUint128)
	// cut_ = pot_ - _realizedFeeReserve(protocolFeesAccumulated, unrealizedInterestCut), checked
	realized := RealizedFeeReserve(protocolFeesAccumulated, unrealizedInterestCut)
	cut = fixedpoint.Sub(&pot, &realized)
	return pot, cut
}

// SurvivingInterestCut is the tracked cut the surviving unpaid interest still carries after a write-off shrank it
// from unpaidBefore to unpaidAfter: pro rata, rounded down, capped at the tracked cut; zero once either is zero.
//
// port of UniPoolPairSupplyIndex._survivingInterestCut.
func SurvivingInterestCut(unrealizedInterestCut, unpaidBefore, unpaidAfter *uint256.Int) uint256.Int {
	if unpaidAfter.IsZero() || unpaidBefore.IsZero() {
		return uint256.Int{}
	}
	// round DOWN: the protocol keeps no more than its exact share of the surviving unpaid interest
	share := fixedpoint.FullMulDiv(unrealizedInterestCut, unpaidAfter, unpaidBefore)
	return fixedpoint.Min(unrealizedInterestCut, &share)
}

// SplitInterestCut splits the tracked cut at a write-off into the survivors' slice (SurvivingInterestCut) and the
// dead slice, both rounded down.
//
// port of UniPoolPairSupplyIndex._splitInterestCut.
func SplitInterestCut(unrealizedInterestCut, unpaidBefore, unpaidAfter *uint256.Int) (surviving, dead uint256.Int) {
	surviving = SurvivingInterestCut(unrealizedInterestCut, unpaidBefore, unpaidAfter)
	dead = fixedpoint.Sub(unrealizedInterestCut, &surviving)
	// round DOWN the dead slice too: the unit an inexact split leaves stays in the pair, ownerless. Short-circuit:
	// the mulmod runs only on a nonzero modulus
	if !dead.IsZero() && !unpaidBefore.IsZero() {
		var rem uint256.Int
		if rem.MulMod(unrealizedInterestCut, unpaidAfter, unpaidBefore); !rem.IsZero() {
			dead = fixedpoint.Sub(&dead, &one)
		}
	}
	return surviving, dead
}

// LpPricingBasis is one side's LP claim basis: ReserveValue's whole raw units.
//
// port of UniPoolPairSupplyIndex._lpPricingBasis.
func LpPricingBasis(reserveShares, l, reserveDust, dustFraction *uint256.Int) uint256.Int {
	basis, _ := ReserveValue(reserveShares, l, reserveDust, dustFraction)
	return basis
}

// The constants the preamble's functions fold. Read only: never the receiver of a uint256 operation.
var (
	// rayPips is RAY * PIPS = 1e33.
	rayPips = *uint256.MustFromDecimal("1000000000000000000000000000000000")

	// rayPipsOverCutFractionScale is RAY * PIPS / CUT_FRACTION_SCALE = 1e33 / 1e21 = 1e12.
	rayPipsOverCutFractionScale = *uint256.NewInt(1_000_000_000_000)
	// maxUint128 is type(uint128).max.
	maxUint128 = func() uint256.Int {
		var m uint256.Int
		m[0], m[1] = ^uint64(0), ^uint64(0)
		return m
	}()
	// zero is the literal 0 of _reserveValue(shares, L, 0, 0).
	zero uint256.Int
)
