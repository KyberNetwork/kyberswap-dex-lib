package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/execmath"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// UniPoolPairSlot: the custody, the proceeds and the norms of a limit-order bucket.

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
	b.FilledYieldValue = fixedpoint.ZeroFloorSub(&b.FilledYieldValue, custodyDebit)
	b.OutputOwed = fixedpoint.Add(&b.OutputOwed, keptProceeds)
	adv := b.advance(keptProceeds, isLent)
	b.YieldFillAcc = fixedpoint.Add(&b.YieldFillAcc, &adv)
}

// closeSlot closes a slot a fill consumed whole: it books the fill, releases a non-lent slot's custody residue from
// Token[in].OrderBalance and, with no member, its pot from Token[out].FillClaimsOwed. The pair keeps the slot for its
// makers at the version it was; no swap reads it again.
//
// port of UniPoolPairSlot._close.
func (x *call) closeSlot(in, out uint8, b *ExecBucket, keptProceeds, custodyDebit *uint256.Int, isLent bool) {
	pot := fixedpoint.Add(&b.OutputOwed, keptProceeds)
	adv := b.advance(keptProceeds, isLent)
	fixedpoint.Add(&b.YieldFillAcc, &adv)
	if isLent {
		return
	}
	x.releaseCustody(in, &b.FilledYieldValue, custodyDebit)
	if b.Count == 0 {
		outSide := &x.s.Token[out]
		outSide.FillClaimsOwed = fixedpoint.ZeroFloorSub(&outSide.FillClaimsOwed, &pot)
	}
}

// releaseCustody takes what a fill left of a closed slot's custody off the side's order balance.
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

// rescaleNorms floors a rescaled slot's norms by SCALE_STEP.
//
// port of UniPoolPairSlot._rescaleNorms.
func (b *ExecBucket) rescaleNorms(isLent bool) {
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
