package unipoolv3

import (
	"github.com/holiman/uint256"

	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/supplyindex"
)

// UniPoolPairState's entry accrual: interest multipliers, supply indices, the protocol's cut, the price band's advance.

// updateState accrues the interest multipliers and the supply indices to block.timestamp and advances the band, once per
// block (a second call of the block only resets the multiplier of a side that repaid every loan).
//
// port of UniPoolPairState.updateState.
func (x *call) updateState() {
	p := &x.s.Pair
	now, last := word(x.now), word(p.LastUpdateTimestamp)
	elapsed := fp.Sub(&now, &last)
	multiplier0 := x.previewInterestMultiplierElapsed(0, &elapsed)
	multiplier1 := x.previewInterestMultiplierElapsed(1, &elapsed)
	x.accrueSupplyIndex(0, &multiplier0)
	x.accrueSupplyIndex(1, &multiplier1)
	x.advanceBand(&elapsed)
	// s.lastUpdateTimestamp = block.timestamp.toUint64()
	p.LastUpdateTimestamp = fp.ToUint64(&now)
}

// accrueSupplyIndex books one accrual step of a side: the reset at mNew under the stored multiplier, nothing at an equal
// one, else the supply index (capped at the lend budget), the multiplier, the carried cut fraction and the protocol cut.
//
// port of UniPoolPairState._accrueSupplyIndex.
func (x *call) accrueSupplyIndex(side uint8, mNew *uint256.Int) {
	t := &x.s.Token[side]
	mOld := &t.InterestMultiplier
	if mNew.Lt(mOld) {
		// uint184(mNew): mNew < mOld, a stored uint184, so the cast keeps it
		t.InterestMultiplier = *mNew
		t.InterestCutFraction = zero
		if !t.ScaledBorrow.IsZero() || !t.UnrealizedInterestCut.IsZero() {
			// uint128(_realizedFeeReserve(pot, cut)): at most the uint128 pot, so the cast keeps it
			t.ProtocolFeesAccumulated = supplyindex.RealizedFeeReserve(&t.ProtocolFeesAccumulated,
				&t.UnrealizedInterestCut)
			t.UnrealizedInterestCut = zero
			t.ScaledBorrow = zero
			x.work.FeeSyncs++
		}
		return
	}
	if mNew.Eq(mOld) {
		return
	}
	protocolInterestFeePips := word(uint64(t.ProtocolInterestFeePips))
	uncappedL, protocolCut, cutFraction := supplyindex.AccrueSupplyIndex(&t.SupplyIndex, mOld, mNew, &t.ScaledBorrow,
		&t.TotalSupplyShares, &protocolInterestFeePips, &t.InterestCutFraction)
	x.writeCappedSupplyIndex(side, &uncappedL)
	// uint184(mNew), uint72(cutFraction): mNew is MAX_INTEREST_MULTIPLIER = 1e54 < 2^184 at most, or the stored
	// uint184 (previewInterestMultiplierElapsed); cutFraction < CUT_FRACTION_SCALE = 1e21 < 2^72: the casts keep them
	t.InterestMultiplier = *mNew
	t.InterestCutFraction = cutFraction
	if !protocolCut.IsZero() {
		x.work.InterestCuts++
		x.work.FeeSyncs++
		if t.ProtocolFeesAccumulated.IsZero() && t.UnrealizedInterestCut.IsZero() {
			x.work.NewPotCuts++
		}
		pot, cut := supplyindex.BookInterestCut(&t.ProtocolFeesAccumulated, &t.UnrealizedInterestCut, &protocolCut)
		// uint128(pot), uint128(cut): cut <= pot <= type(uint128).max, the casts keep them
		t.ProtocolFeesAccumulated = pot
		t.UnrealizedInterestCut = cut
	}
}

// writeCappedSupplyIndex writes the index one step leaves once the lent shares' part is capped at the lend budget,
// then credits the reserve what the cap takes.
//
// port of UniPoolPairState._writeCappedSupplyIndex.
func (x *call) writeCappedSupplyIndex(side uint8, uncappedL *uint256.Int) {
	t := &x.s.Token[side]
	index := t.SupplyIndex
	newL, reserveCredit, reserveCreditFraction := x.capLentAccrual(side, &index, uncappedL)
	t.SupplyIndex = newL
	// reserveCredit | reserveCreditFraction != 0
	var credited uint256.Int
	credited.Or(&reserveCredit, &reserveCreditFraction)
	if !credited.IsZero() {
		x.creditReserveInflow(side, &reserveCredit, &reserveCreditFraction)
	}
}

// capLentAccrual is UniPoolPairSupplyIndex._capLentAccrual on the side's share ledger and lend budget: the identity
// on an unmoved index and within the budget.
//
// port of UniPoolPairState._capLentAccrual.
func (x *call) capLentAccrual(side uint8, index, uncappedL *uint256.Int) (newL, credit, creditFraction uint256.Int) {
	x.work.Accruals++
	if uncappedL.Eq(index) {
		return *uncappedL, zero, zero
	}
	t := &x.s.Token[side]
	lendBudget := x.lendBudget(side, &t.PricingReserve)
	// uint256(token.lentOrderTotal) + token.lentCollatTotal + token.supplyBalance
	lentTotal := fp.Add(&t.LentOrderTotal, &t.LentCollatTotal)
	lentTotal = fp.Add(&lentTotal, &t.SupplyBalance)
	if !lentTotal.Gt(&lendBudget) {
		return *uncappedL, zero, zero
	}
	step := fp.Sub(uncappedL, index)
	var lentStep uint256.Int
	lentStep, credit, creditFraction = supplyindex.CapLentAccrual(&step, &t.ReserveShares, &t.TotalSupplyShares,
		&lendBudget, &lentTotal)
	newL = fp.Add(index, &lentStep)
	return newL, credit, creditFraction
}

// creditReserveInflow folds a pricing-reserve inflow into the side's reserve shares, total supply shares and banked
// dust: the LP basis rises by exactly the inflow. Every check runs before the writes.
//
// port of UniPoolPairState._creditReserveInflow.
func (x *call) creditReserveInflow(side uint8, amount, addedFraction *uint256.Int) {
	t := &x.s.Token[side]
	shares, newDust, newFraction := supplyindex.FoldReserveInflow(amount, addedFraction, &t.ReserveDust,
		&t.ReserveDustFraction, &t.SupplyIndex)
	// uint128 reserveSharesAfter = token.reserveShares + shares.toUint128(): a checked uint128 addition
	shares128 := fp.ToUint128(&shares)
	reserveSharesAfter := checkedAddBits(&t.ReserveShares, &shares128, 128)
	// uint160 totalSupplySharesAfter = token.totalSupplyShares + uint160(shares): shares is below 2^128 (checked
	// above), so the cast keeps it; a checked uint160 addition
	totalSupplySharesAfter := checkedAddBits(&t.TotalSupplyShares, &shares, 160)
	reserveDustAfter := fp.ToUint128(&newDust)
	t.ReserveShares = reserveSharesAfter
	t.ReserveDust = reserveDustAfter
	t.TotalSupplyShares = totalSupplySharesAfter
	// uint96(newFraction): the fold's fraction is below RAY = 1e27 < 2^96, so the cast keeps it
	t.ReserveDustFraction = newFraction
}

// hasLoans reports whether the side holds an open loan.
//
// port of UniPoolPairState._hasLoans.
func (x *call) hasLoans(side uint8) bool { return len(x.s.Loans[side]) != 0 }
