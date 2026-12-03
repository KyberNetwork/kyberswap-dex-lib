//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/execmath"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/supplyindex"
)

// The swap-reached part of UniPoolPairClaim: a sweep's delivery budgets, the front booking of a lent fill's growth and the surplus advance
// it settles, the fill custody legs and the rescale; plus the three transient reads of UniPoolPairUtils the claim
// ledger and the sweep make. The exits' payout bases, the admission gate and the projected twins are reached by no swap
// and are not ported. A `TokenStorage storage side` is the side index (0 token0, 1 token1); `frontedYield` and every
// signed value are int256 two's-complement words. No `unchecked` block: every operator is checked.

// sweepBudgets is a sweep pass's delivery budgets off one balance read: the non-lent order floor, the physical
// collective lent exits may draw, the backing surplus funding delivered growth, and, when the lent budget is not zero,
// the fronting ceiling, the two-bucket capacity headroom and the supplier-net receivable past the positive front.
//
// port of UniPoolPairClaim.sweepBudgets.
func (x *call) sweepBudgets(side uint8) (deadBudget, lentBudget, surplus, frontable, headroom, receivableRoom uint256.Int) {
	t := &x.s.Token[side]
	backing := x.backingBalance(side)
	nonLentOrder := fp.ZeroFloorSub(&t.OrderBalance, &t.LentOrderTotal)
	// fixedClaims = side.fillClaimsOwed + _realizedFeeReserve(side)
	feeReserve := x.realizedFeeReserve(side)
	fixedClaims := fp.Add(&t.FillClaimsOwed, &feeReserve)
	// seniorFloors = uint256(side.collateralBalance).zeroFloorSub(side.lentCollatTotal) + fixedClaims
	seniorFloors := fp.ZeroFloorSub(&t.CollateralBalance, &t.LentCollatTotal)
	seniorFloors = fp.Add(&seniorFloors, &fixedClaims)
	var deadCover uint256.Int
	surplus, deadCover = x.backingSurplus(side, &backing, &nonLentOrder, &fixedClaims)
	// lentBudget_ = backing.zeroFloorSub(nonLentOrder + seniorFloors)
	floors := fp.Add(&nonLentOrder, &seniorFloors)
	lentBudget = fp.ZeroFloorSub(&backing, &floors)
	// deadBudget_ = min(nonLentOrder, min(backing.zeroFloorSub(seniorFloors), deadCover))
	free := fp.ZeroFloorSub(&backing, &seniorFloors)
	inner := fp.Min(&free, &deadCover)
	deadBudget = fp.Min(&nonLentOrder, &inner)
	if !lentBudget.IsZero() {
		frontable, headroom, receivableRoom = x.frontableAndHeadroom(side, &lentBudget)
	}
	return deadBudget, lentBudget, surplus, frontable, headroom, receivableRoom
}

// backingBalance is the side's physical balance plus the principal a flash loan of its token has out.
//
// port of UniPoolPairClaim._backingBalance: `side.tokenAddress.balanceOf(address(this))`
// is the state's BalanceOf.
func (x *call) backingBalance(side uint8) uint256.Int {
	t := &x.s.Token[side]
	out := x.flashOutstanding(t.TokenAddress)
	return fp.Add(&t.BalanceOf, &out)
}

// bookInterestLeg books leg onto the signed front ledger: a negative ledger absorbs it whole, a positive excursion
// stops at the positive front ceiling, the int128 edge saturates; growth paid past the booking, or a rising front while
// a surplus advance stands, settles the advance. legBooked is a uint128, frontedAfter an int128 word.
//
// port of UniPoolPairClaim._bookInterestLeg.
func (x *call) bookInterestLeg(side uint8, leg, paid *uint256.Int) (legBooked, frontedAfter uint256.Int) {
	t := &x.s.Token[side]
	current := t.FrontedYield
	booked := current
	var advanceStands bool
	// a zero leg reads no ceiling: a fill whose pass books none of its growth still settles the advance
	if !leg.IsZero() {
		booked, advanceStands = x.frontAfter(side, leg)
	}
	// frontedAfter_ = int128(booked): `current <= booked <= max(current, the caps)`, inside int128
	frontedAfter = booked
	t.FrontedYield = frontedAfter
	// legBooked_ = uint128(uint256(booked - current)): booked − current is a checked int256 subtraction
	rise := fp.SSub(&booked, &current)
	legBooked = rise
	legBooked[2], legBooked[3] = 0, 0
	// if (paid > legBooked_ || (advanceStands && booked > current)) settleSurplusAdvance(side, paid - legBooked_, booked)
	if paid.Gt(&legBooked) || (advanceStands && booked.Sgt(&current)) {
		unbooked := fp.Sub(paid, &legBooked)
		x.settleSurplusAdvance(side, &unbooked, &booked)
	}
	return legBooked, frontedAfter
}

// settleSurplusAdvance grows the side's surplus advance by unbooked, then keeps it inside the receivable the front
// leaves. frontedAfter is an int256 word.
//
// port of UniPoolPairClaim.settleSurplusAdvance.
func (x *call) settleSurplusAdvance(side uint8, unbooked, frontedAfter *uint256.Int) {
	isToken0 := isToken0Side(side)
	before := x.surplusAdvanceOf(side, isToken0)
	// a parked side advances too: the write-down that erases its dead interest drops the part that interest backed
	advance := fp.SaturatingAdd(&before, unbooked)
	// _advanceRoom(side, side.interestMultiplier, frontedAfter > 0 ? uint256(frontedAfter) : 0)
	var posFront uint256.Int
	if frontedAfter.Sign() > 0 {
		posFront = *frontedAfter
	}
	room := x.advanceRoom(side, &x.s.Token[side].InterestMultiplier, &posFront)
	kept := fp.Min(&advance, &room)
	x.setSurplusAdvance(side, isToken0, &before, &kept)
}

// clampSurplusAdvance lowers the side's surplus advance to room and returns what it dropped (the liquidation's write-down
// calls it; ported here with the advance's other writers).
//
// port of UniPoolPairClaim.clampSurplusAdvance.
func (x *call) clampSurplusAdvance(side uint8, room *uint256.Int) (dropped uint256.Int) {
	isToken0 := isToken0Side(side)
	advance := x.surplusAdvanceOf(side, isToken0)
	if advance.Gt(room) {
		dropped = fp.Sub(&advance, room)
		x.setSurplusAdvance(side, isToken0, &advance, room)
	}
	return dropped
}

// surplusAdvanceOf is the side's surplus advance: zero unless its surplusAdvanced flag is set.
//
// port of UniPoolPairClaim._surplusAdvanceOf.
func (x *call) surplusAdvanceOf(side uint8, isToken0 bool) uint256.Int {
	if !x.s.Token[side].SurplusAdvanced {
		return zero
	}
	if isToken0 {
		return x.s.Pair.SurplusAdvance0
	}
	return x.s.Pair.SurplusAdvance1
}

// setSurplusAdvance stores the side's surplus advance, saturated at uint128, and its flag; an unchanged advance writes
// nothing.
//
// port of UniPoolPairClaim._setSurplusAdvance.
func (x *call) setSurplusAdvance(side uint8, isToken0 bool, before, advance *uint256.Int) {
	if advance.Eq(before) {
		return
	}
	// uint128(min(advance, type(uint128).max))
	stored := fp.Min(advance, &maxUint128)
	if isToken0 {
		x.s.Pair.SurplusAdvance0 = stored
	} else {
		x.s.Pair.SurplusAdvance1 = stored
	}
	x.s.Token[side].SurplusAdvanced = !stored.IsZero()
}

// advanceRoom is the supplier-net receivable at interestMultiplier past posFront; zero once the side has no debt.
//
// port of UniPoolPairClaim._advanceRoom.
func (x *call) advanceRoom(side uint8, interestMultiplier, posFront *uint256.Int) uint256.Int {
	t := &x.s.Token[side]
	if t.TotalBorrowed.IsZero() {
		return zero
	}
	unpaid := supplyindex.SupplierUnpaidInterest(&t.ScaledBorrow, interestMultiplier, &t.TotalBorrowed,
		&t.UnrealizedInterestCut, &t.InterestCutFraction)
	return fp.ZeroFloorSub(&unpaid, posFront)
}

// frontAfter is the front ledger a booking of leg would leave (an int256 word inside int128), and whether a surplus
// advance stands where it leaves a positive front.
//
// port of UniPoolPairClaim._frontAfter.
func (x *call) frontAfter(side uint8, leg *uint256.Int) (booked uint256.Int, advanceStands bool) {
	t := &x.s.Token[side]
	current := t.FrontedYield
	// booked_ = current + int256(min(leg, uint256(uint128(type(int128).max)))): a checked int256 addition
	step := fp.Min(leg, &maxInt128)
	booked = fp.SAdd(&current, &step)
	if booked.Sign() > 0 {
		posCeiling := x.positiveFrontCeiling(side, &current)
		if booked.Sgt(&posCeiling) {
			booked = posCeiling
		}
		advanceStands = t.SurplusAdvanced
	}
	if booked.Sgt(&maxInt128) {
		booked = maxInt128
	}
	return booked, advanceStands
}

// positiveFrontCeiling is the highest front a positive booking may leave: min(supplier receivable, side cap less the
// debt), never below current. Both are int256 words.
//
// port of UniPoolPairClaim._positiveFrontCeiling.
func (x *call) positiveFrontCeiling(side uint8, current *uint256.Int) uint256.Int {
	receivable := x.supplierReceivable(side)
	// round the cap DOWN (borrow-gate side): the envelope never overstates the headroom
	capTotal := x.sideCap(side, false)
	envelope := fp.ZeroFloorSub(&capTotal, &x.s.Token[side].TotalBorrowed)
	// ceiling_ = int256(min(receivable, envelope)): an unchecked conversion of a uint256
	ceiling := fp.Min(&receivable, &envelope)
	if ceiling.Slt(current) {
		ceiling = *current
	}
	return ceiling
}

// supplierReceivable is the supplier-net unpaid interest, zero while this transaction's walk left the side parked.
//
// port of UniPoolPairClaim._supplierReceivable.
func (x *call) supplierReceivable(side uint8) uint256.Int {
	if x.parked(isToken0Side(side)) {
		return zero
	}
	t := &x.s.Token[side]
	return supplyindex.SupplierUnpaidInterest(&t.ScaledBorrow, &t.InterestMultiplier, &t.TotalBorrowed,
		&t.UnrealizedInterestCut, &t.InterestCutFraction)
}

// isToken0Side reports whether side is the token0 ledger.
//
// port of UniPoolPairClaim._isToken0Side: the storage-slot identity is the side index.
func isToken0Side(side uint8) bool {
	return side == 0
}

// realizedFeeReserve is the physically present slice of the side's protocol fee pot.
//
// port of UniPoolPairClaim._realizedFeeReserve.
func (x *call) realizedFeeReserve(side uint8) uint256.Int {
	t := &x.s.Token[side]
	return supplyindex.RealizedFeeReserve(&t.ProtocolFeesAccumulated, &t.UnrealizedInterestCut)
}

// rescaleBucket lifts a partially filled sub-bucket whose factor fell under RESCALE_FLOOR by SCALE_STEP, opens its
// next scale and floors its norms by the step. The ended scale's accumulator goes to execScaleAcc, which no swap reads: that write and the event are not modelled.
//
// port of UniPoolPairClaim.rescaleBucket.
func rescaleBucket(b *ExecBucket, isLent bool) {
	// factor = uint256(bucket.remainingFactor) * ExecMath.SCALE_STEP
	factor := fp.Mul(&b.RemainingFactor, &execmath.ScaleStep)
	// assert(factor >= MIN_ENTRY_FACTOR * SCALE_STEP && factor < RAY)
	floor := fp.Mul(&execmath.MinEntryFactor, &execmath.ScaleStep)
	if factor.Lt(&floor) || !factor.Lt(fp.RAY) {
		revert.Throw(revert.Panic(revert.PanicAssert))
	}
	ended := b.Scale
	// d.scale = ended + 1: a checked uint64 addition
	if ended == ^uint64(0) {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	// d.scaleEndAcc = Slot._acc(bucket, isLent): the execScaleAcc word and the event's, neither modelled
	_ = b.acc(isLent)
	b.RemainingFactor = fp.ToUint128(&factor)
	b.Scale = ended + 1
	b.rescaleNorms(isLent)
}

// applyFillCustody is one fill's custody legs: the delivered growth's booking, then the orderBalance and
// lentOrderTotal debits, each floored at zero. legBooked is a uint128.
//
// port of UniPoolPairClaim._applyFillCustody.
func (x *call) applyFillCustody(side uint8, growthPaid, growth, custodyDebit, yieldPrincipalFilled *uint256.Int) (
	legBooked uint256.Int) {
	if !growthPaid.IsZero() {
		legBooked, _ = x.bookInterestLeg(side, growth, growthPaid)
	}
	t := &x.s.Token[side]
	// uint128(uint256(side.orderBalance).zeroFloorSub(custodyDebit)): never above the uint128 it came from
	t.OrderBalance = fp.ZeroFloorSub(&t.OrderBalance, custodyDebit)
	t.LentOrderTotal = fp.ZeroFloorSub(&t.LentOrderTotal, yieldPrincipalFilled)
	return legBooked
}

// backingSurplus is backing plus gross debt less every booked claim on the side, zero-floored, and the same with the
// non-lent order floor counted as an asset (the dead cover).
//
// port of UniPoolPairClaim._backingSurplus.
func (x *call) backingSurplus(side uint8, backing, nonLentOrder, fixedClaims *uint256.Int) (surplus,
	deadCover uint256.Int) {
	t := &x.s.Token[side]
	// assets = backing + side.totalBorrowed + Availability._posFront(side)
	front := x.posFront(side)
	assets := fp.Add(backing, &t.TotalBorrowed)
	assets = fp.Add(&assets, &front)
	// claims = pricingReserve + orderBalance + collateralBalance + supplyBalance + fixedClaims, left to right
	claims := fp.Add(&t.PricingReserve, &t.OrderBalance)
	claims = fp.Add(&claims, &t.CollateralBalance)
	claims = fp.Add(&claims, &t.SupplyBalance)
	claims = fp.Add(&claims, fixedClaims)
	surplus = fp.ZeroFloorSub(&assets, &claims)
	covered := fp.Add(&assets, nonLentOrder)
	deadCover = fp.ZeroFloorSub(&covered, &claims)
	return surplus, deadCover
}

// frontableAndHeadroom is frontableAndHeadroomAt on the transaction's recorded verdict alone.
//
// port of UniPoolPairClaim._frontableAndHeadroom.
func (x *call) frontableAndHeadroom(side uint8, physical *uint256.Int) (frontable, envelope, receivable uint256.Int) {
	return x.frontableAndHeadroomAt(side, physical, false)
}

// frontableAndHeadroomAt is the side's fronting ceiling min(envelope, receivable, physical), the envelope sideCap less
// the gross debt and the receivable past the positive front, the receivable also zero on parked.
//
// port of UniPoolPairClaim._frontableAndHeadroomAt.
func (x *call) frontableAndHeadroomAt(side uint8, physical *uint256.Int, parked bool) (frontable, envelope,
	receivable uint256.Int) {
	posFront := x.posFront(side)
	grossBorrowed := fp.Add(&x.s.Token[side].TotalBorrowed, &posFront)
	capTotal := x.sideCap(side, false)
	envelope = fp.ZeroFloorSub(&capTotal, &grossBorrowed)
	// (parked ? 0 : _supplierReceivable(side)).zeroFloorSub(posFront)
	var supplier uint256.Int
	if !parked {
		supplier = x.supplierReceivable(side)
	}
	receivable = fp.ZeroFloorSub(&supplier, &posFront)
	inner := fp.Min(&receivable, physical)
	frontable = fp.Min(&envelope, &inner)
	return frontable, envelope, receivable
}

// flashOutstanding is the principal of token a flash loan of the pair has out in this transaction, 0 for another
// token or when none runs.
//
// port of UniPoolPairUtils._flashOutstanding: the two FLASH_OUT_* slots are s.Tx.Flash.
func (x *call) flashOutstanding(token Address) uint256.Int {
	if x.s.Tx.Flash.Token != token {
		return zero
	}
	return x.s.Tx.Flash.Amount
}

// parked reports whether the transaction's last liquidation walk left the side parked.
//
// port of UniPoolPairUtils._parked: PARKED_TSLOT is s.Tx.Parked.
func (x *call) parked(isToken0 bool) bool {
	if isToken0 {
		return x.s.Tx.Parked[0]
	}
	return x.s.Tx.Parked[1]
}

// Read-only words of the claim ledger. Never the receiver of a uint256 operation.
var (
	// maxUint128 is type(uint128).max.
	maxUint128 = func() uint256.Int { var z uint256.Int; z[0], z[1] = ^uint64(0), ^uint64(0); return z }()
	// maxInt128 is type(int128).max as an int256 word (and uint256(uint128(type(int128).max))).
	maxInt128 = func() uint256.Int { var z uint256.Int; z[0], z[1] = ^uint64(0), ^uint64(0)>>1; return z }()
)
