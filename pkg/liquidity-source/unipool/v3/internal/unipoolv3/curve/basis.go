package curve

import (
	"github.com/holiman/uint256"

	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// The pure part of UniPoolPairPriceEma: the swap's execution
// basis (effective reserves reconstructed at the consumed band anchor, fast tier then bisection), the walk-end
// spot and anchor, and the classified solve of a reserve pair. No `unchecked` block: every operator is checked.

// SpotFromGetP is the marginal spot in the band's orientation, getP·priceScale/WAD, rounded up or down.
//
// port of UniPoolPairPriceEma._spotFromGetP.
func SpotFromGetP(getPWad, priceScale *uint256.Int, roundUp bool) uint256.Int {
	if roundUp {
		return fp.FullMulDivUp(getPWad, priceScale, wad)
	}
	return fp.FullMulDiv(getPWad, priceScale, wad)
}

// WalkEndSpot is the marginal spot where an anchored leg on curve stopped, on its cached d, rounded outward in the
// walk's direction (up for a token1-out leg).
//
// port of UniPoolPairPriceEma._walkEndSpot.
func WalkEndSpot(c *State, isToken0Out bool) uint256.Int {
	p := getPOnCachedD(c)
	return SpotFromGetP(&p, &c.PriceScale, !isToken0Out)
}

// WalkedAnchor is walkEnd when it lies outside both the anchor and the committed spot, else the anchor unchanged;
// outward only, never zero.
//
// port of UniPoolPairPriceEma._walkedAnchor.
func WalkedAnchor(anchor, walkEnd, spot *uint256.Int, isToken0Out bool) uint256.Int {
	if isToken0Out {
		if !walkEnd.IsZero() && walkEnd.Lt(anchor) && walkEnd.Lt(spot) {
			return *walkEnd
		}
		return *anchor
	}
	if walkEnd.Gt(anchor) && walkEnd.Gt(spot) {
		return *walkEnd
	}
	return *anchor
}

// ExecutionBasis is the curve leg's pricing state: a copy of c with effective reserves at the consumed-side
// anchor (priceSell for token0-out, priceBuy otherwise), or a copy of c when inactive or unpriceable.
//
// port of UniPoolPairPriceEma.executionBasis.
func ExecutionBasis(c *State, isToken0Out bool, priceBuy, priceSell *uint256.Int) State {
	anchor := priceBuy
	if isToken0Out {
		anchor = priceSell
	}
	return executionBasis(c, isToken0Out, anchor, false, &zero)
}

// ExecutionBasisAtSolvedD is ExecutionBasis for a caller that already solved c's raw reserves (solvedD nonzero iff
// they priced): that solve stands in for the priceability probe.
//
// port of UniPoolPairPriceEma.executionBasisAtSolvedD.
func ExecutionBasisAtSolvedD(c *State, isToken0Out bool, priceBuy, priceSell, solvedD *uint256.Int) State {
	anchor := priceBuy
	if isToken0Out {
		anchor = priceSell
	}
	return executionBasis(c, isToken0Out, anchor, true, solvedD)
}

// executionBasis is the body of both entry points.
//
// port of UniPoolPairPriceEma._executionBasis.
func executionBasis(c *State, isToken0Out bool, anchor *uint256.Int, solved bool, solvedD *uint256.Int) State {
	// _copyRaw: a field-wise copy; the caller's state keeps its raw reserves
	out := *c
	if !BasisInDomain(c) {
		return out
	}
	priceable := !solvedD.IsZero()
	if !solved {
		_, priceable = TrySolveReserveD(c)
	}
	if !priceable {
		return out
	}
	p := getPOnCachedD(c)
	pick := ExecutionPick(&p, &c.PriceScale, isToken0Out, anchor)
	if pick.IsZero() {
		return out
	}
	ApplyExecutionBasis(&out, isToken0Out, &pick)
	return out
}

// BasisInDomain reports whether the cached d and the reserves admit a basis at all (d in [MinD, MaxD], both
// reserves nonzero); false prices the leg raw.
//
// port of UniPoolPairPriceEma._basisInDomain.
func BasisInDomain(c *State) bool {
	return !c.D.Lt(MinD) && !c.D.Gt(MaxD) && !c.Reserve0.IsZero() && !c.Reserve1.IsZero()
}

// getPOnCachedD is the value-unit get_p of c's raw reserves on its cached d.
//
// port of UniPoolPairPriceEma._getPOnCachedD.
func getPOnCachedD(c *State) uint256.Int {
	v0, v1 := ValueBalances(c)
	return GetP(&c.Ann, &c.Gamma, &v0, &v1, &c.D)
}

// ExecutionPick is the consumed-side anchor when it is displaced beyond the floored spot, else zero.
//
// port of UniPoolPairPriceEma._executionPick.
func ExecutionPick(getP, priceScale *uint256.Int, isToken0Out bool, anchor *uint256.Int) uint256.Int {
	if getP.IsZero() {
		return zero
	}
	spot := SpotFromGetP(getP, priceScale, false)
	if isToken0Out {
		if !anchor.Lt(&spot) {
			return zero
		}
		return *anchor
	}
	if !anchor.Gt(&spot) {
		return zero
	}
	return *anchor
}

// ApplyExecutionBasis writes the effective reserves at pick into c in place; a failed solve, or a zero or
// uint128-overflowing reserve, leaves it raw. rebased reports whether c now carries the effective reserves.
//
// port of UniPoolPairPriceEma._applyExecutionBasis.
func ApplyExecutionBasis(c *State, isToken0Out bool, pick *uint256.Int) (rebased bool) {
	var targetP uint256.Int
	if isToken0Out {
		targetP = fp.FullMulDiv(pick, wad, &c.PriceScale)
	} else {
		targetP = fp.FullMulDivUp(pick, wad, &c.PriceScale)
	}
	ok, x0, x1 := ReconstructBasis(c, !isToken0Out, &targetP)
	if !ok {
		return false
	}
	r0 := fp.Div(&x0, &c.Precision0)
	r1 := fp.FullMulDiv(&x1, wad, &c.PriceScale)
	r1 = fp.Div(&r1, &c.Precision1)
	if r0.IsZero() || r1.IsZero() || r0.Gt(&maxUint128) || r1.Gt(&maxUint128) {
		return false
	}
	c.Reserve0 = r0
	c.Reserve1 = r1
	return true
}

var maxUint128 = func() uint256.Int { var z uint256.Int; z.Sub(&twoPow128, &one); return z }()

// ReconstructBasis is the effective value-unit reserves at targetP on the live D: the fast tier warm-started from
// the live balance product, the canonical bisection on a miss.
//
// port of UniPoolPairPriceEma._reconstructBasis.
func ReconstructBasis(c *State, favorCredit bool, targetP *uint256.Int) (bool, uint256.Int, uint256.Int) {
	// uWarm = (reserve0 * precision0) * (reserve1 * precision1).fullMulDiv(priceScale, WAD)
	a := fp.Mul(&c.Reserve0, &c.Precision0)
	b := fp.Mul(&c.Reserve1, &c.Precision1)
	b = fp.FullMulDiv(&b, &c.PriceScale, wad)
	uWarm := fp.Mul(&a, &b)
	if ok, x0, x1, _ := TryFastReconstruct(&c.Ann, &c.Gamma, &c.D, targetP, favorCredit, &uWarm); ok {
		return ok, x0, x1
	}
	if favorCredit {
		return TryReconstructForCredit(&c.Ann, &c.Gamma, &c.D, targetP)
	}
	return TryReconstructForDebt(&c.Ann, &c.Gamma, &c.D, targetP)
}

// ValueBalances is c's reserves in the value unit: (reserve0·precision0, reserve1·precision1·priceScale/WAD).
//
// port of UniPoolPairPriceEma._valueBalances.
func ValueBalances(c *State) (value0, value1 uint256.Int) {
	value0 = fp.Mul(&c.Reserve0, &c.Precision0)
	value1 = fp.Mul(&c.Reserve1, &c.Precision1)
	value1 = fp.FullMulDiv(&value1, &c.PriceScale, wad)
	return value0, value1
}

// SolveDAndSpot re-solves D from value-unit balances (verifying dCandidate when nonzero) and prices the pre-scale
// spot get_p; any domain failure is a status: OutOfBounds for absolute scale, OutOfRatio for relative geometry.
//
// port of UniPoolPairPriceEma._solveDAndSpot.
func SolveDAndSpot(ann, gamma, value0, value1, dCandidate *uint256.Int) (status Priceability, d, liveSpotWad uint256.Int) {
	hi := fp.Max(value0, value1)
	if hi.Lt(MinX) || hi.Gt(MaxX) {
		return OutOfBounds, zero, zero
	}
	var ok bool
	if dCandidate.IsZero() {
		d, ok = TryGetD(ann, gamma, value0, value1)
	} else {
		d, ok = TryGetDVerified(ann, gamma, value0, value1, dCandidate)
	}
	if !ok {
		if d.IsZero() {
			return OutOfRatio, zero, zero
		}
		return OutOfBounds, zero, zero
	}
	return Priced, d, GetP(ann, gamma, value0, value1, &d)
}

// GetPOnCachedD is getPOnCachedD for the storage-bound callers outside this package (sweepBasis,
// UniPoolPairPriceEma). It adds no arithmetic: the port is getPOnCachedD above.
func GetPOnCachedD(c *State) uint256.Int {
	return getPOnCachedD(c)
}
