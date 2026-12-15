package unipoolv3

import (
	"slices"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/execmath"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// UniPoolPairFlip: a filled order that rests again, flipped, on the other grid at the same tick.

// flipLeg is UniPoolPairFlip.Leg: one cell leg as a flip books into it.
type flipLeg struct {
	PotNorm   uint256.Int
	Factor    uint256.Int
	FreshOpen bool
	Tag       uint8
	IsToken0  bool
}

// flipOnFill splits a dead fill's reserved output (makerOutput + makerFee) by norm between the cell's pot and the
// plain members, and books the pot's tranche into the cell's leg on the other grid at the same tick (its pot, or its
// idle when the tranche is under the minimum). b is the filled dead sub-bucket before the fill.
//
// port of UniPoolPairFlip.flipOnFill.
func (x *call) flipOnFill(b *ExecBucket, isToken0Out bool, tick int32, reservedOutput *uint256.Int, fresh bool) (
	flipped, kept uint256.Int) {
	if fresh {
		// a FRESH slot's plain norm is zero: the pot's tranche is the whole output
		flipped = *reservedOutput
	} else {
		fixedNorm := b.liveNorm(false, true)
		potNorm := b.PotNorm
		// round down both tranches: what neither takes stays in the pair, unreserved
		flipped = fp.FullMulDiv(reservedOutput, &potNorm, &fixedNorm)
		plain := fp.Sub(&fixedNorm, &potNorm)
		kept = fp.FullMulDiv(reservedOutput, &plain, &fixedNorm)
	}
	if flipped.IsZero() {
		return zero, kept
	}
	x.work.Flips++
	leg := x.readPotLeg(!isToken0Out, tick)
	norm := x.normFor(&leg, &flipped)
	x.book(tick, &leg, &flipped, &norm)
	// uint128 value = flipped_.toUint128(): the OrderFlipped event's, checked
	fp.ToUint128(&flipped)
	return flipped, kept
}

// normFor is the pot norm amount books on leg at its factor; zero leaves it idle in the cell: a pot opened below the
// side's minimum.
//
// port of UniPoolPairFlip._normFor.
func (x *call) normFor(leg *flipLeg, amount *uint256.Int) uint256.Int {
	// round down: the pot never rests above what entered
	norm := execmath.Normalize(amount, &leg.Factor)
	if leg.PotNorm.IsZero() {
		minimum := x.minTokenAmount(leg.IsToken0)
		if amount.Lt(&minimum) {
			norm = zero
		}
	}
	return norm
}

// readPotLeg reads one cell leg's pot (on the side's dead sub-bucket at its current version) and the factor a booking
// would normalize at.
//
// port of UniPoolPairFlip._readPotLeg.
func (x *call) readPotLeg(isToken0 bool, tick int32) (leg flipLeg) {
	dead := &x.s.Exec[sideOf(isToken0)].at(tick).Dead
	leg.IsToken0, leg.Tag = isToken0, dead.Tag
	// an untagged slot registered nothing at its version, a drained one holds no member nor pot: both open at RAY
	if leg.Tag == 0 || leg.Tag&execmath.SlotDrained != 0 {
		leg.FreshOpen, leg.Factor = true, *fp.RAY
		return leg
	}
	b := &dead.Bucket
	if leg.Tag&execmath.SlotPot != 0 {
		leg.PotNorm = b.PotNorm
	}
	switch {
	case leg.Tag&execmath.SlotFresh != 0:
		leg.FreshOpen, leg.Factor = leg.PotNorm.IsZero(), *fp.RAY
	case leg.PotNorm.IsZero() && b.Count == 0:
		leg.FreshOpen, leg.Factor = true, *fp.RAY
	default:
		leg.Factor = b.RemainingFactor
	}
	return leg
}

// book books amount into the leg's pot (norm) on its side's dead sub-bucket, or into the cell's idle when norm is zero,
// with its custody in orderBalance; a pot booking re-tags the slot and sets the tick's bitmap bit.
//
// port of UniPoolPairFlip._book.
func (x *call) book(tick int32, leg *flipLeg, amount, norm *uint256.Int) {
	if amount.IsZero() {
		return
	}
	side := sideOf(leg.IsToken0)
	t := &x.s.Token[side]
	// side.orderBalance = (uint256(side.orderBalance) + amount).toUint128()
	ob := fp.Add(&t.OrderBalance, amount)
	t.OrderBalance = fp.ToUint128(&ob)
	if norm.IsZero() {
		cell := x.cellAt(tick)
		if leg.IsToken0 {
			idle := fp.Add(&cell.Idle0, amount)
			cell.Idle0 = fp.ToUint128(&idle)
		} else {
			idle := fp.Add(&cell.Idle1, amount)
			cell.Idle1 = fp.ToUint128(&idle)
		}
		return
	}
	e := x.s.Exec[side].edit(tick)
	b := &e.Dead.Bucket
	x.work.wrote(side, tick)
	if leg.Tag == 0 {
		x.work.NewSlotFlips++
	}
	// an untagged or drained slot opens FRESH and a FRESH one stays so
	fresh := leg.Tag == 0 || leg.Tag&(execmath.SlotDrained|execmath.SlotFresh) != 0
	if !fresh && leg.FreshOpen {
		b.RemainingFactor = fp.ToUint128(&leg.Factor)
	}
	b.PotNorm = fp.Add(&leg.PotNorm, norm)
	e.Populated = true
	e.Dead.Tag = execmath.SlotOpen | execmath.SlotPot
	if fresh {
		b.assertLiveSlot()
		e.Dead.Tag |= execmath.SlotFresh
		// a drained slot's stale accumulator and plain norm are zeroed, unless it drained FRESH: both are zero
		if leg.Tag == execmath.SlotDrained {
			b.clearDrained()
		}
	} else {
		b.joinPot(amount)
		// State.emitExecBucket's reads that can revert (Slot._bucketData): the live-slot assert and the checked
		// orderFixedNorm + potNorm; the event itself is not modelled
		b.assertLiveSlot()
		fp.Add(&b.OrderFixedNorm, &b.PotNorm)
	}
}

// cellAt is s.flipCell[tick] as a storage pointer: the cell, inserted in tick order when absent (a mapping read of an
// absent key is the zero cell). The pointer is valid until the next insertion into Cells.
func (x *call) cellAt(tick int32) *FlipCell {
	if !x.ownsCells {
		x.s.Cells, x.ownsCells = slices.Clone(x.s.Cells), true
	}
	i, ok := slices.BinarySearchFunc(x.s.Cells, tick, func(c CellAt, tick int32) int { return int(c.Tick - tick) })
	if !ok {
		x.s.Cells = slices.Insert(x.s.Cells, i, CellAt{Tick: tick})
	}
	return &x.s.Cells[i].Cell
}

// minTokenAmount is the raw minimum position size of the side an order sells.
//
// port of UniPoolPairLimitOrder._minTokenAmount.
func (x *call) minTokenAmount(inputIsToken0 bool) uint256.Int {
	if inputIsToken0 {
		return x.s.Pair.MinTokenAmount0
	}
	return x.s.Pair.MinTokenAmount1
}

// sideOf is the side index of an isToken0 flag.
func sideOf(isToken0 bool) uint8 {
	if isToken0 {
		return 0
	}
	return 1
}
