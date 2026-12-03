//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"sort"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/execmath"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tickmath"
)

// The swap-reached part of UniPoolPairFlip: a dead fill's flip of its pot's tranche onto the other grid at the same tick, and the cell
// leg it books into; plus UniPoolPairLimitOrder._minTokenAmount, the one field read of that library the flip makes.
// The deposits, redemptions, transfers and previews are reached by no swap and are not ported; the events
// (_emitFreshPot, _emitCell, State.emitExecBucket) are not modelled, emitExecBucket's two revert-capable reads kept.
// No `unchecked` block: every operator is checked.

// flipLeg is UniPoolPairFlip.Leg: one cell leg as a flip books into it. Value is left zero
// by every swap path (_readPotLeg); the deposit path that fills it is not ported.
type flipLeg struct {
	Value     uint256.Int
	PotNorm   uint256.Int
	Factor    uint256.Int
	Version   uint64 // uint232, a 60-bit leg
	FreshOpen bool
	Tag       uint8
	IsToken0  bool
	KeepIdle  bool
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
	leg := x.readPotLeg(!isToken0Out, tick)
	norm := x.normFor(&leg, &flipped)
	x.book(tick, &leg, &flipped, &norm)
	// uint128 value = flipped_.toUint128(): the OrderFlipped event's, checked
	fp.ToUint128(&flipped)
	return flipped, kept
}

// normFor is the pot norm amount books on leg at its factor; zero parks it in idle: a leg kept idle, or a pot opened
// below the side's minimum.
//
// port of UniPoolPairFlip._normFor.
func (x *call) normFor(leg *flipLeg, amount *uint256.Int) uint256.Int {
	if leg.KeepIdle {
		return zero
	}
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
// would normalize at, its Value left zero.
//
// port of UniPoolPairFlip._readPotLeg.
func (x *call) readPotLeg(isToken0 bool, tick int32) (leg flipLeg) {
	g := &x.s.Exec[sideOf(isToken0)]
	leg.IsToken0 = isToken0
	leg.Version, leg.Tag = g.read(tick, false)
	// an untagged slot registered nothing at its version, a drained one holds no member nor pot: both open at RAY
	if leg.Tag == 0 || leg.Tag&execmath.SlotDrained != 0 {
		leg.FreshOpen, leg.Factor = true, *fp.RAY
		return leg
	}
	// a tagged leg is a tick the grid holds (its version word is not zero)
	b := &g.sub(tick, false).Bucket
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
	g := &x.s.Exec[side]
	b := &g.sub(tick, false).Bucket
	// an untagged or drained slot opens FRESH and a FRESH one stays so
	fresh := leg.Tag == 0 || leg.Tag&(execmath.SlotDrained|execmath.SlotFresh) != 0
	if !fresh && leg.FreshOpen {
		b.RemainingFactor = fp.ToUint128(&leg.Factor)
	}
	// `leg.potNorm` is this transaction's read of the same slot, and no fill (so no rescale) runs in between
	potNorm := fp.Add(&leg.PotNorm, norm)
	b.PotNorm = potNorm
	if fresh {
		b.assertLiveSlot()
		// a drained slot's stale accumulator and plain norm are zeroed, unless it drained FRESH: both are zero
		if leg.Tag == execmath.SlotDrained {
			b.clearDrained()
		}
	} else {
		b.joinPot(amount)
	}
	tag := execmath.SlotOpen | execmath.SlotPot
	if fresh {
		tag |= execmath.SlotFresh
	}
	if leg.Tag != tag {
		g.setTag(tick, false, tag)
	}
	bitmapSet(g, tickmath.BitmapIndex(tick))
	if !fresh {
		// State.emitExecBucket's reads that can revert (Slot._bucketData, UniPoolPairSlot): the live-slot
		// assert and the checked orderFixedNorm + potNorm; the event itself is not modelled
		b.assertLiveSlot()
		fp.Add(&b.OrderFixedNorm, &b.PotNorm)
	}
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

// cellAt is s.flipCell[tick] as a storage pointer: the cell, inserted in tick order when absent (a mapping read of an
// absent key is the zero cell). The pointer is valid until the next insertion into Cells.
func (x *call) cellAt(tick int32) *FlipCell {
	cells := x.s.Cells
	i := sort.Search(len(cells), func(i int) bool { return cells[i].Tick >= tick })
	if i == len(cells) || cells[i].Tick != tick {
		x.s.Cells = append(x.s.Cells, CellAt{})
		copy(x.s.Cells[i+1:], x.s.Cells[i:])
		x.s.Cells[i] = CellAt{Tick: tick}
	}
	return &x.s.Cells[i].Cell
}

// sideOf is the side index of an isToken0 flag.
func sideOf(isToken0 bool) uint8 {
	if isToken0 {
		return 0
	}
	return 1
}
