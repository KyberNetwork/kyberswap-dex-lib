package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/execmath"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// UniPoolPairSlot: the custody, the proceeds and the norms of a limit-order bucket. A close parks a slot: its pot under
// the PARKED bit of filledYieldValue, its accumulator in the norm word.

// slotParked is UniPoolPairSlot.PARKED, 1 << 255.
var slotParked = func() uint256.Int { var z uint256.Int; z.SetOne(); z.Lsh(&z, 255); return z }()

// parked reports whether a custody word carries the PARKED tag: `word & PARKED != 0`.
//
// port of UniPoolPairSlot._parked.
func parked(word *uint256.Int) bool {
	var t uint256.Int
	t.And(word, &slotParked)
	return !t.IsZero()
}

// assertLive asserts a custody word is untagged: Panic(0x01) when it is parked.
//
// port of UniPoolPairSlot._assertLive.
func assertLive(word *uint256.Int) {
	if parked(word) {
		revert.Throw(revert.Panic(revert.PanicAssert))
	}
}

// acc is the slot's reward-debt accumulator, on either layout.
//
// port of UniPoolPairSlot._acc.
func (b *ExecBucket) acc(isLent bool) uint256.Int {
	if !parked(&b.FilledYieldValue) {
		return b.YieldFillAcc
	}
	if isLent {
		return b.OrderNormShares
	}
	return b.OrderFixedNorm
}

// custody is the slot's custody mirror, 0 once parked.
//
// port of UniPoolPairSlot._custody.
func (b *ExecBucket) custody() uint256.Int {
	var c uint256.Int
	word := b.FilledYieldValue
	if !parked(&word) {
		c = word
	}
	return c
}

// advance is the accumulator advance one fill books on the slot: its kept proceeds per unit of the members' norm,
// rounded down (lent: per orderNormShares, which a landed lent fill keeps nonzero; non-lent: per the plain norm
// orderFixedNorm, 0 when it or the proceeds are).
//
// port of UniPoolPairSlot._advance.
func (b *ExecBucket) advance(keptProceeds *uint256.Int, isLent bool) uint256.Int {
	if isLent {
		return fixedpoint.FullMulDiv(keptProceeds, fixedpoint.AccScale, &b.OrderNormShares)
	}
	var adv uint256.Int
	if !b.OrderFixedNorm.IsZero() && !keptProceeds.IsZero() {
		adv = fixedpoint.FullMulDiv(keptProceeds, fixedpoint.AccScale, &b.OrderFixedNorm)
	}
	return adv
}

// bookFill books a fill that leaves the slot at its version: custody, pot and accumulator in place.
//
// port of UniPoolPairSlot._bookFill.
func (b *ExecBucket) bookFill(keptProceeds, custodyDebit *uint256.Int, isLent bool) {
	word := b.FilledYieldValue
	assertLive(&word)
	b.FilledYieldValue = fixedpoint.ZeroFloorSub(&word, custodyDebit)
	b.OutputOwed = fixedpoint.Add(&b.OutputOwed, keptProceeds)
	adv := b.advance(keptProceeds, isLent)
	b.YieldFillAcc = fixedpoint.Add(&b.YieldFillAcc, &adv)
}

// writeFreshCustody writes a FRESH slot's custody, its pot norm less custodyDebit floored at zero.
//
// port of UniPoolPairSlot._writeFreshCustody.
func (b *ExecBucket) writeFreshCustody(custodyDebit *uint256.Int) {
	assertLive(&b.FilledYieldValue)
	b.FilledYieldValue = fixedpoint.ZeroFloorSub(&b.PotNorm, custodyDebit)
}

// closeSlot closes a slot a fill consumed whole: it books the fill, releases a non-lent slot's custody residue from
// Token[in].OrderBalance and, with no member, its pot from Token[out].FillClaimsOwed, then parks the pot and the
// accumulator (or keeps the live layout when nothing is parked). b is the slot the fill consumed, at the version its
// leg held before the caller's bump: a copy the state drops, which no swap reads again; only the two ledgers reach the
// state.
//
// port of UniPoolPairSlot._close.
func (x *call) closeSlot(in, out uint8, b *ExecBucket, keptProceeds, custodyDebit *uint256.Int, isLent bool) {
	word := b.FilledYieldValue
	assertLive(&word)
	potBefore := b.OutputOwed
	accBefore := b.YieldFillAcc
	pot := fixedpoint.Add(&potBefore, keptProceeds)
	adv := b.advance(keptProceeds, isLent)
	acc := fixedpoint.Add(&accBefore, &adv)
	claimants := true
	if !isLent {
		x.releaseCustody(in, &word, custodyDebit)
		if b.Count == 0 {
			claimants = false
			outSide := &x.s.Token[out]
			outSide.FillClaimsOwed = fixedpoint.ZeroFloorSub(&outSide.FillClaimsOwed, &pot)
			pot.Clear()
		}
	}
	if !claimants || !pot.Lt(&slotParked) {
		// no claimant to park for, or a pot the tag cannot sit above: the slot keeps the live layout
		b.FilledYieldValue.Clear()
		b.OutputOwed, b.YieldFillAcc = pot, acc
		return
	}
	b.FilledYieldValue.Or(&pot, &slotParked)
	if isLent {
		b.OrderNormShares = acc
	} else {
		b.OrderFixedNorm = acc
	}
	b.OutputOwed.Clear()
	b.YieldFillAcc.Clear()
}

// releaseCustody takes what a fill left of a slot's custody off the side's order balance: uint128(uint256(
// side.orderBalance).zeroFloorSub(residue)), at most the uint128 orderBalance, so the cast keeps it.
func (x *call) releaseCustody(side uint8, custody, custodyDebit *uint256.Int) {
	t := &x.s.Token[side]
	residue := fixedpoint.ZeroFloorSub(custody, custodyDebit)
	t.OrderBalance = fixedpoint.ZeroFloorSub(&t.OrderBalance, &residue)
}

// drainSlot books a memberless non-lent slot's drain in place: its custody residue off Token[in].OrderBalance, its
// accumulator advanced and its pot residue off Token[out].FillClaimsOwed (a FRESH slot: its pot norm is its
// custody, nothing else to book).
//
// port of UniPoolPairSlot._drain.
func (x *call) drainSlot(in, out uint8, b *ExecBucket, keptProceeds, custodyDebit *uint256.Int, fresh bool) {
	assertLive(&b.FilledYieldValue)
	if fresh {
		x.releaseCustody(in, &b.PotNorm, custodyDebit)
		return
	}
	x.releaseCustody(in, &b.FilledYieldValue, custodyDebit)
	adv := b.advance(keptProceeds, false)
	b.YieldFillAcc = fixedpoint.Add(&b.YieldFillAcc, &adv)
	potResidue := fixedpoint.Add(&b.OutputOwed, keptProceeds)
	b.OutputOwed.Clear()
	outSide := &x.s.Token[out]
	outSide.FillClaimsOwed = fixedpoint.ZeroFloorSub(&outSide.FillClaimsOwed, &potResidue)
}

// liveNorm is the slot's norm on its leg: orderNormShares lent, orderFixedNorm (+ potNorm when hasPot) non-lent.
//
// port of UniPoolPairSlot._liveNorm.
func (b *ExecBucket) liveNorm(isLent, hasPot bool) uint256.Int {
	if isLent {
		return b.OrderNormShares
	}
	if hasPot {
		return fixedpoint.Add(&b.OrderFixedNorm, &b.PotNorm)
	}
	return b.OrderFixedNorm
}

// joinPot registers a pot booking's custody on the slot.
//
// port of UniPoolPairSlot._joinPot.
func (b *ExecBucket) joinPot(custody *uint256.Int) {
	word := b.FilledYieldValue
	assertLive(&word)
	b.FilledYieldValue = fixedpoint.Add(&word, custody)
}

// clearDrained zeroes a drained slot's stale accumulator and plain norm as a FRESH pot booking reopens it.
//
// port of UniPoolPairSlot._clearDrained.
func (b *ExecBucket) clearDrained() {
	b.YieldFillAcc.Clear()
	b.OrderFixedNorm.Clear()
}

// assertLiveSlot asserts the slot is not parked: Panic(0x01) when it is.
//
// port of UniPoolPairSlot._assertLiveSlot.
func (b *ExecBucket) assertLiveSlot() {
	assertLive(&b.FilledYieldValue)
}

// rescaleNorms floors a rescaled slot's norms by SCALE_STEP.
//
// port of UniPoolPairSlot._rescaleNorms.
func (b *ExecBucket) rescaleNorms(isLent bool) {
	assertLive(&b.FilledYieldValue)
	if isLent {
		b.OrderNormShares = fixedpoint.Div(&b.OrderNormShares, &execmath.ScaleStep)
		b.OrderYieldPrincipalNorm = fixedpoint.Div(&b.OrderYieldPrincipalNorm, &execmath.ScaleStep)
		return
	}
	// the total floors whole, so the plain part keeps the unit the two floors of its parts would drop
	total := fixedpoint.Add(&b.OrderFixedNorm, &b.PotNorm)
	total = fixedpoint.Div(&total, &execmath.ScaleStep)
	b.PotNorm = fixedpoint.Div(&b.PotNorm, &execmath.ScaleStep)
	b.OrderFixedNorm = fixedpoint.Sub(&total, &b.PotNorm)
}
