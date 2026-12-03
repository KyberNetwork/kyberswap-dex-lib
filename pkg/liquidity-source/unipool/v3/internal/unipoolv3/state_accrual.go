//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/supplyindex"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tickmath"
)

// The entry accrual of UniPoolPairState: updateState and its closure (the interest multipliers, the supply indices with their
// protocol cut and lend-budget cap, the band advance, lastUpdateTimestamp), the reserve inflow fold the cap credits
// through (_creditReserveInflow), the loan grid's lowest tick and the side's loan test;
// and UniPoolPairUtils._lpSupply. The SYNC_DIRTY_TSLOT tags and ACCRUAL_SPOT_TSLOT feed events only and are not
// modelled. No `unchecked` block: every operator is checked.

// updatedState is UniPoolPairState.UpdatedState: both interest multipliers and both
// loans' yield accumulators (token0 loans read token1's supply index, and the reverse).
type updatedState struct {
	InterestMultiplier0, InterestMultiplier1, YieldAccumulator0, YieldAccumulator1 uint256.Int
}

// updateState accrues the interest multipliers and the supply indices to block.timestamp and advances the band,
// once per block (the same-block fast path assembles the state from storage unless a multiplier reset is pending).
//
// port of UniPoolPairState.updateState.
func (x *call) updateState() (state updatedState) {
	p := &x.s.Pair
	t0, t1 := &x.s.Token[0], &x.s.Token[1]
	// uint256 elapsed = block.timestamp - s.lastUpdateTimestamp
	now, last := word(x.now), word(p.LastUpdateTimestamp)
	elapsed := fp.Sub(&now, &last)
	if elapsed.IsZero() {
		m0 := t0.InterestMultiplier
		m1 := t1.InterestMultiplier
		if (m0.Eq(fp.RAY) || !t0.TotalBorrowed.IsZero()) && (m1.Eq(fp.RAY) || !t1.TotalBorrowed.IsZero()) {
			state.InterestMultiplier0 = m0
			state.InterestMultiplier1 = m1
			state.YieldAccumulator0 = t1.SupplyIndex
			state.YieldAccumulator1 = t0.SupplyIndex
			return state
		}
	}
	mOld0 := t0.InterestMultiplier
	mOld1 := t1.InterestMultiplier
	state.InterestMultiplier0 = x.previewInterestMultiplierElapsed(0, &elapsed)
	state.InterestMultiplier1 = x.previewInterestMultiplierElapsed(1, &elapsed)
	x.accrueSupplyIndex(0, &mOld0, &state.InterestMultiplier0)
	x.accrueSupplyIndex(1, &mOld1, &state.InterestMultiplier1)
	state.YieldAccumulator0 = t1.SupplyIndex
	state.YieldAccumulator1 = t0.SupplyIndex
	// (,, uint256 bandSpot) = PriceEma._advanceBand(s, elapsed): bandSpot goes to ACCRUAL_SPOT_TSLOT, events only
	x.advanceBand(&elapsed)
	// _tagSync(SYNC_ACCRUAL): events only
	p.LastUpdateTimestamp = fp.ToUint64(&now)
	return state
}

// accrueSupplyIndex books one accrual step of a side: the reset at mNew < mOld, nothing at mNew == mOld, else the
// supply index (capped at the lend budget), the multiplier, the carried cut fraction and the protocol cut.
//
// port of UniPoolPairState._accrueSupplyIndex.
func (x *call) accrueSupplyIndex(side uint8, mOld, mNew *uint256.Int) {
	t := &x.s.Token[side]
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
			// _tagSync(SYNC_FEE); _tagDebtSync(isToken0): events only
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
		pot, cut := supplyindex.BookInterestCut(&t.ProtocolFeesAccumulated, &t.UnrealizedInterestCut, &protocolCut)
		// uint128(pot), uint128(cut): cut <= pot <= type(uint128).max, the casts keep them
		t.ProtocolFeesAccumulated = pot
		t.UnrealizedInterestCut = cut
		// _tagSync(SYNC_FEE): events only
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
		// _tagSharesSync(isToken0): events only
	}
}

// previewUncappedAccrual is the step _accrueSupplyIndex would take at mNew before the lend-budget cap: the index,
// the tracked cut and the carried fraction.
//
// port of UniPoolPairState._previewUncappedAccrual.
func (x *call) previewUncappedAccrual(side uint8, mNew *uint256.Int) (uncappedL, unrealizedCut,
	cutFraction uint256.Int) {
	t := &x.s.Token[side]
	uncappedL = t.SupplyIndex
	mOld := t.InterestMultiplier
	if mNew.Lt(&mOld) {
		return uncappedL, zero, zero
	}
	protocolInterestFeePips := word(uint64(t.ProtocolInterestFeePips))
	var cut uint256.Int
	uncappedL, cut, cutFraction = supplyindex.AccrueSupplyIndex(&t.SupplyIndex, &mOld, mNew, &t.ScaledBorrow,
		&t.TotalSupplyShares, &protocolInterestFeePips, &t.InterestCutFraction)
	_, unrealizedCut = supplyindex.BookInterestCut(&t.ProtocolFeesAccumulated, &t.UnrealizedInterestCut, &cut)
	return uncappedL, unrealizedCut, cutFraction
}

// capLentAccrual is UniPoolPairSupplyIndex._capLentAccrual on the side's share ledger and lend budget: the identity
// on an unmoved index and within the budget.
//
// port of UniPoolPairState._capLentAccrual.
func (x *call) capLentAccrual(side uint8, index, uncappedL *uint256.Int) (newL, credit, creditFraction uint256.Int) {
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

// previewSupplyAccrual is what _accrueSupplyIndex would write at mNew: the index, the tracked cut, its carried
// fraction, and the reserve credit the lend-budget cap books.
//
// port of UniPoolPairState._previewSupplyAccrual.
func (x *call) previewSupplyAccrual(side uint8, mNew *uint256.Int) (index, unrealizedCut, cutFraction, reserveCredit,
	reserveCreditFraction uint256.Int) {
	var uncappedL uint256.Int
	uncappedL, unrealizedCut, cutFraction = x.previewUncappedAccrual(side, mNew)
	stored := x.s.Token[side].SupplyIndex
	index, reserveCredit, reserveCreditFraction = x.capLentAccrual(side, &stored, &uncappedL)
	return index, unrealizedCut, cutFraction, reserveCredit, reserveCreditFraction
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

// checkedAddBits is Solidity's checked `a + b` in a uintN type (N = bits < 256): Panic(0x11) when the sum needs more
// than bits bits. a and b are values of that type.
func checkedAddBits(a, b *uint256.Int, bits int) uint256.Int {
	sum := fp.Add(a, b)
	if sum.BitLen() > bits {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	return sum
}

// findLowestTickIn is the lowest populated tick of the side's loan grid at or above searchStart, bounded by grid's
// maxTick; int24Max when none.
//
// port of UniPoolPairState._findLowestTick: its bitmap is the side's tickBitmap, the only
// one the swap path passes it.
func (x *call) findLowestTickIn(side uint8, searchStart int32, grid TickGrid) int32 {
	floorIndex := tickmath.BitmapIndex(tickmath.MaxTick(unitGrid(grid)))
	index := findLastSet(&x.s.Loans[side], tickmath.BitmapIndex(searchStart), floorIndex)
	if index == bitmapNotFound {
		return int24Max
	}
	return tickmath.TickFromIndex(index)
}

// findLowestTick is findLowestTickIn on the pair's own grid, the argument of the swap path's caller
// (UniPoolPairLiquidateCommit._settleBorrowedSide, UniPoolPairLiquidateCommit: s.tickGrid).
func (x *call) findLowestTick(side uint8, searchStart int32) int32 {
	return x.findLowestTickIn(side, searchStart, x.s.Pair.TickGrid)
}

// hasLoans reports whether the side holds an open loan: lowestTick is int24Max exactly while its loan bitmap is
// empty.
//
// port of UniPoolPairState._hasLoans.
func (x *call) hasLoans(side uint8) bool {
	return x.s.Token[side].LowestTick != int24Max
}

// lpSupply is the LP total supply the pair keeps.
//
// port of UniPoolPairUtils._lpSupply.
func (x *call) lpSupply() uint256.Int {
	return x.s.Pair.LpSupply
}
