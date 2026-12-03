//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tickmath"
)

// The forward part of UniPoolPairSweepPlan: planSplit and its closure, the candidate cutoff, the lazy full-fill projection, the locator,
// the deciding probes and the positioning seam. planInverse (the exact-out walk) and _searchBoundary are not ported; the
// closure's inverse branches are kept as the source writes them, unreached until then. The test seams are not ported.
// Counts and indices (the source's uint256 k, count, good, bad, …) are uint64, every subtraction of them checked;
// the gallops' steps stay uint256 words, shifted with the EVM's wrap. No `unchecked` block.

// posSolve and posSnap are SplitPlan.mode's two values.
const (
	posSolve uint8 = 0
	posSnap  uint8 = 1
)

// splitPlan is UniPoolPairSweepPlan.SplitPlan. Prices, CumW and CumF are the source's
// memory arrays; planSplit backs the first two by its own stack buffers when they fit.
type splitPlan struct {
	Start      uint64
	Count      uint64
	Projected  uint64
	CumW       []uint256.Int
	Proj       sweepPass
	Memo       curve.Bracket
	Inverse    bool
	Target     uint256.Int
	CumF       []uint256.Int
	Good       uint64
	GoodNeed   uint256.Int
	Bad        uint64
	Mode       uint8
	Prices     []uint256.Int
	Truncated  bool
	Near       uint64
	NearBehind bool
}

// planLocator is UniPoolPairSweepPlan.Locator: the boundary lies in [K0, Bad).
type planLocator struct {
	K0    uint64
	Bad   uint64
	X0    uint256.Int
	X1    uint256.Int
	Reach uint256.Int
}

// subIdx is the checked uint256 `a - b` of two counts: Panic(0x11) below zero.
func subIdx(a, b uint64) uint64 {
	if a < b {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	return a - b
}

// planSplit is the in-path split: how many in-path walls fill (kStar), the curve input positioning the spot at the
// boundary one, and, when the whole book fills, the final residual's get_y and the residual it was solved for. ctx
// and p are the caller's by value (an ABI copy: the bracket the plan writes into ctx stays here).
//
// port of UniPoolPairSweepPlan.planSplit.
func (x *call) planSplit(ctx sweepCtx, side uint8, ticks []int32, start, nTicks uint64, p sweepPass) (kStar uint64,
	posInput, yFinal, netFinal uint256.Int) {
	var plan splitPlan
	// _openPlan's two memory arrays, prices (nTicks − start long) and cumW (count long, count <= nTicks − start), on
	// this frame's stack when they fit: assigned here, where plan is a local, so neither buffer escapes
	var pricesBuf, cumWBuf [hardMaxFillTicks]uint256.Int
	if n := subIdx(nTicks, start); n <= hardMaxFillTicks {
		plan.Prices, plan.CumW = pricesBuf[:n], cumWBuf[:n]
	} else {
		plan.Prices, plan.CumW = make([]uint256.Int, n), make([]uint256.Int, n)
	}
	openPlan(&ctx, ticks, start, nTicks, &p, &plan)
	if plan.Count == 0 {
		return 0, zero, zero, zero
	}
	var k0 uint64
	// a hint of kStar == 0 ran the unreached short-circuit (UniPoolPairSweep._planCleared): it is unhinted
	if ctx.PlanHint > 1 {
		k := min(ctx.PlanHint-1, plan.Count)
		loc := planLocator{K0: 0, Bad: plan.Bad}
		first := k
		if k == 0 {
			first = 1
		}
		k0 = x.locate(&ctx, side, ticks, &plan, &p, &loc, first, 1)
		// the unreached short-circuit a hint skips: its own verdict books nothing
		if k0 == 0 && stopsShortAt(&ctx, &p.Curve, &p.InRemaining, &plan.Prices[0]) {
			return 0, zero, zero, zero
		}
	} else {
		loc := planLocator{K0: 1, Bad: plan.Bad}
		k0 = x.locate(&ctx, side, ticks, &plan, &p, &loc, 2, 2)
	}
	if k0 == plan.Count {
		yFinal, netFinal = x.fillsWholeBook(&ctx, side, ticks, &plan, &p)
		if !yFinal.IsZero() {
			return k0, zero, yFinal, netFinal
		}
	}
	kStar, posInput = x.boundaryFrom(&ctx, side, ticks, &plan, &p, k0)
	return kStar, posInput, zero, zero
}

// fillsWholeBook reports, as the final residual's get_y (zero otherwise) and that residual, whether the budget fills
// every candidate whole and still moves the planning curve past the last B by the margin.
//
// port of UniPoolPairSweepPlan._fillsWholeBook.
func (x *call) fillsWholeBook(ctx *sweepCtx, side uint8, ticks []int32, plan *splitPlan, p *sweepPass) (yFinal,
	netFinal uint256.Int) {
	c := &p.Curve
	// the residual prices on reserveD, the positioning on c.d: one curve, or no shortcut
	if p.ReserveD.IsZero() || !p.ReserveD.Eq(&c.D) {
		return zero, zero
	}
	last := subIdx(plan.Count, 1)
	x.projectTo(ctx, side, ticks, plan, last)
	if plan.Projected != last {
		return zero, zero
	}
	coin0 := ctx.InCoin == 0
	{
		var funded uint256.Int
		if last != 0 {
			funded = plan.CumW[last-1]
		}
		if !p.InRemaining.Gt(&funded) {
			return zero, zero
		}
		left := fp.Sub(&p.InRemaining, &funded)
		if last != 0 {
			lastW := word(last)
			mean := fp.Div(&funded, &lastW)
			left = fp.ZeroFloorSub(&left, &mean)
		}
		end := endBalance(c, coin0, &left, false)
		hi := fp.Mul(&c.D, &bracketHiMul)
		if end.Gt(&hi) {
			return zero, zero
		}
	}
	b := plan.Prices[last]
	plan.Proj.UnderFilled = false
	x.quoteFillTick(ctx, side, tickAt(ticks, plan.Start+last), &b, &plan.Proj)
	plan.CumW[last] = fp.Sub(&unboundedFlow, &plan.Proj.InRemaining)
	plan.Projected = plan.Count
	if plan.Proj.UnderFilled || !p.InRemaining.Gt(&plan.CumW[last]) {
		return zero, zero
	}
	netFinal = fp.Sub(&p.InRemaining, &plan.CumW[last])
	yFinal = endsPast(ctx, c, &netFinal, &b)
	if yFinal.IsZero() {
		netFinal = zero
	}
	return yFinal, netFinal
}

// endsPast is the get_y of the curve end net alone reaches, when that end lies past b by the stop-short margin on the
// residual's own solve; zero otherwise.
//
// port of UniPoolPairSweepPlan._endsPast.
func endsPast(ctx *sweepCtx, c *curve.State, net, b *uint256.Int) uint256.Int {
	coin0 := ctx.InCoin == 0
	// tryGetDyOn's own IN balance and get_y for this input: the solve the residual reuses
	xIn := endBalance(c, coin0, net, false)
	lo := fp.Div(&c.D, &bracketLoDiv)
	if xIn.Lt(&lo) {
		return zero
	}
	hi := fp.Mul(&c.D, &bracketHiMul)
	if xIn.Gt(&hi) {
		return zero
	}
	y, ok := curve.TryGetY(&c.Ann, &c.Gamma, &xIn, &c.D)
	if !ok {
		return zero
	}
	target := targetPwad(b, &c.PriceScale)
	if coin0 {
		pEnd := curve.GetP(&c.Ann, &c.Gamma, &xIn, &y, &c.D)
		if pEnd.Gt(&target) {
			gap := fp.Sub(&pEnd, &target)
			margin := fp.Div(&target, &stopShortMarginDiv)
			if gap.Gt(&margin) {
				return y
			}
		}
	} else {
		pEnd := curve.GetP(&c.Ann, &c.Gamma, &y, &xIn, &c.D)
		if pEnd.Lt(&target) {
			gap := fp.Sub(&target, &pEnd)
			margin := fp.Div(&target, &stopShortMarginDiv)
			if gap.Gt(&margin) {
				return y
			}
		}
	}
	return zero
}

// openPlan opens the plan: the planning curve's near certificate, the candidate cutoff (the caller's bound, the
// budget's reach, the bracket's far end; a near prefix between the spot and the bracket), the prefix sums and the
// projection pass on the pass's budgets under the unbounded flow. plan.Prices comes in nTicks − start long and
// plan.CumW at least as long (the caller's arrays, planSplit), zero: CumW leaves count long.
//
// port of UniPoolPairSweepPlan._openPlan.
func openPlan(ctx *sweepCtx, ticks []int32, start, nTicks uint64, p *sweepPass, plan *splitPlan) {
	// each bracket end is solved at most once per pass
	liveCert(ctx, p)
	plan.Start = start
	// plan_.prices = new uint256[](nTicks - start): the caller's
	grid := unitGrid(ctx.Grid)
	for start+plan.Count < nTicks {
		b := tickmath.PriceAtTick(tickAt(ticks, start+plan.Count), grid)
		plan.Prices[plan.Count] = b
		if clamped := clampToBound(ctx, &b); !clamped.Eq(&b) {
			break // beyond the caller's bound: out of reach by policy
		}
		// bridge WAD spot → WAD pre-scale get_p for the bracket range gate
		target := targetPwad(&b, &p.Curve.PriceScale)
		// past the whole budget's own curve end by the stop-short margin: every count misses it and the ones after
		if beyondReach(ctx, &target) {
			plan.Truncated = inBracket(ctx, &p.Curve, &target)
			break
		}
		if !inBracket(ctx, &p.Curve, &target) {
			// past the NEAR end the tick lies between the spot and the bracket
			if !pastNearEnd(ctx, &target) {
				break
			}
			plan.Near++
		}
		plan.Count++
	}
	if plan.Near != 0 {
		plan.NearBehind = ctx.Anchored && insideNearEnd(ctx, &p.Curve)
		// a near prefix the curve has not passed positions at the first candidate inside the bracket: none, no fill
		if !plan.NearBehind && plan.Count == plan.Near {
			plan.Count = 0
		}
	}
	if plan.Count == 0 {
		return
	}

	// plan_.cumW = new uint256[](plan_.count): the caller's array, cut to the count
	plan.CumW = plan.CumW[:plan.Count]
	plan.Bad = plan.Count + 1
	plan.Proj = sweepPass{
		InRemaining:     unboundedFlow,
		DeadBudget:      p.DeadBudget,
		LentBudget:      p.LentBudget,
		SurplusBudget:   p.SurplusBudget,
		FrontBudget:     p.FrontBudget,
		CapacityBudget:  p.CapacityBudget,
		UncountedBudget: p.UncountedBudget,
		CountedLent:     p.CountedLent,
		Headroom:        p.Headroom,
		UnbookedBudget:  p.UnbookedBudget,
		ReceivableRoom:  p.ReceivableRoom,
		FrontCredit:     p.FrontCredit,
		LendBorrowBps:   p.LendBorrowBps,
		Curve:           p.Curve,
		ReserveD:        p.ReserveD,
	}
}

// locate narrows the boundary's bracket from count c (a gallop by step, then bisection) on the curve's reach alone; it
// decides nothing, and arms the memo at the last priced curve end.
//
// port of UniPoolPairSweepPlan._locate.
func (x *call) locate(ctx *sweepCtx, side uint8, ticks []int32, plan *splitPlan, p *sweepPass, loc *planLocator, c,
	step0 uint64) uint64 {
	var step uint256.Int
	step.SetUint64(step0)
	for loc.K0+1 < loc.Bad {
		verdict := x.located(ctx, side, ticks, plan, p, loc, c)
		if verdict == 2 { //nolint:staticcheck // the source's own branch order
			if jumpsToLast(ctx, plan, p, loc, c) {
				step.SetUint64(loc.Bad)
			}
		} else if verdict == 0 {
			step.Clear()
		}
		if !step.IsZero() {
			// c = min(loc.k0 + step, loc.bad - 1)
			var reach uint256.Int
			reach.SetUint64(loc.K0)
			reach = fp.Add(&reach, &step)
			c = subIdx(loc.Bad, 1)
			if reach.IsUint64() && reach.Uint64() < c {
				c = reach.Uint64()
			}
		} else {
			// c = loc.k0 + (loc.bad - loc.k0) / 2
			c = loc.K0 + subIdx(loc.Bad, loc.K0)/2
		}
		step.Lsh(&step, 1) // step <<= 1, wrapping
	}
	k0 := loc.K0
	// the last curve end lies next to the boundary: the first deciding solve starts there, its point canonical
	if !loc.X0.IsZero() {
		armPoint(&plan.Memo, &loc.X0, &loc.X1)
	}
	return k0
}

// jumpsToLast reports whether the walls up to the bracket's last count, at the projected mean, and the curve fit what
// is left, so the last count is the next probe.
//
// port of UniPoolPairSweepPlan._jumpsToLast.
func jumpsToLast(ctx *sweepCtx, plan *splitPlan, p *sweepPass, loc *planLocator, k uint64) bool {
	if plan.Inverse || k < 2 || loc.Reach.IsZero() {
		return true
	}
	top := subIdx(loc.Bad, 1)
	funded := plan.CumW[k-2]
	left := fp.Sub(&p.InRemaining, &funded)
	// walls = funded * (top - k + 1) / (k - 1)
	span := word(subIdx(top, k))
	span = fp.AddU(&span, 1)
	walls := fp.Mul(&funded, &span)
	prior := word(k - 1)
	walls = fp.Div(&walls, &prior)
	last := plan.Prices[subIdx(top, 1)]
	spot := ctx.Spot0
	toLast := fp.Dist(&spot, &last)
	toReach := fp.Dist(&spot, &loc.Reach)
	if toReach.IsZero() {
		return true
	}
	// past this reach the last price leaves nothing for the walls, and below it the scaling stays under `left`
	if toLast.Gt(&toReach) {
		return false
	}
	// jump_ = left >= walls && left - walls >= left.fullMulDiv(toLast, toReach)
	if left.Lt(&walls) {
		return false
	}
	spare := fp.Sub(&left, &walls)
	scaled := fp.FullMulDiv(&left, &toLast, &toReach)
	return !spare.Lt(&scaled)
}

// located probes count k on the curve's reach: 0 when k is out of reach, 1 when located, 2 when every deeper count of
// the bracket is too.
//
// port of UniPoolPairSweepPlan._located.
func (x *call) located(ctx *sweepCtx, side uint8, ticks []int32, plan *splitPlan, p *sweepPass, loc *planLocator,
	k uint64) uint8 {
	x.projectTo(ctx, side, ticks, plan, subIdx(k, 1))
	left, rem := planLeft(plan, p, k)
	if !left {
		loc.Bad = k
		return 0
	}
	priced, reach := planReach(ctx, &p.Curve, &rem, plan.Inverse, loc)
	if !priced {
		loc.K0 = k
		return 1
	}
	loc.Reach = reach
	return planBound(ctx, plan, loc, k, &reach)
}

// planLeft is what the first k − 1 full fills leave of the budget (forward) or the target output (inverse), and
// whether anything is left.
//
// port of UniPoolPairSweepPlan._left.
func planLeft(plan *splitPlan, p *sweepPass, k uint64) (bool, uint256.Int) {
	total := &p.InRemaining
	if plan.Inverse {
		total = &plan.Target
	}
	var funded uint256.Int
	if k >= 2 {
		if plan.Inverse {
			funded = plan.CumF[k-2]
		} else {
			funded = plan.CumW[k-2]
		}
	}
	if !total.Lt(&funded) {
		return true, fp.Sub(total, &funded)
	}
	return false, zero
}

// planBound narrows the locator by probe k's reach, widened by the stop-short margin.
//
// port of UniPoolPairSweepPlan._bound.
func planBound(ctx *sweepCtx, plan *splitPlan, loc *planLocator, k uint64, reachIn *uint256.Int) uint8 {
	// widened by the stop-short margin
	margin := fp.Div(reachIn, &stopShortMarginDiv)
	var reach uint256.Int
	if ctx.IsToken0Out {
		reach = fp.Sub(reachIn, &margin)
	} else {
		reach = fp.Add(reachIn, &margin)
	}
	if !within(ctx, &plan.Prices[k-1], &reach) {
		loc.Bad = k
		// a shallower count is left more for the curve: one priced inside this reach is located as well
		for j := k - 1; j > loc.K0; j-- {
			if within(ctx, &plan.Prices[j-1], &reach) {
				loc.K0 = j
				break
			}
		}
		return 0
	}
	loc.K0 = k
	// a deeper count is left less for the curve: the first priced past this reach is out of it
	for j := k + 1; j < loc.Bad; j++ {
		if !within(ctx, &plan.Prices[j-1], &reach) {
			loc.Bad = j
			return 1
		}
	}
	return 2
}

// within reports whether b sits at or before reach in the sweep direction.
//
// port of UniPoolPairSweepPlan._within.
func within(ctx *sweepCtx, b, reach *uint256.Int) bool {
	if ctx.IsToken0Out {
		return !b.Lt(reach)
	}
	return !b.Gt(reach)
}

// planReach is the spot where the planning curve ends when amount alone is fed (forward) or drawn (inverse), its end
// point recorded on loc; false where the end leaves the bracket's caps or get_y refuses it.
//
// port of UniPoolPairSweepPlan._reach.
func planReach(ctx *sweepCtx, c *curve.State, amount *uint256.Int, inverse bool, loc *planLocator) (bool,
	uint256.Int) {
	coin := ctx.InCoin
	if inverse {
		coin = ctx.OutCoin
	}
	coin0 := coin == 0
	xv := endBalance(c, coin0, amount, inverse)
	lo := fp.Div(&c.D, &bracketLoDiv)
	if xv.Lt(&lo) {
		return false, zero
	}
	hi := fp.Mul(&c.D, &bracketHiMul)
	if xv.Gt(&hi) {
		return false, zero
	}
	y, inDomain := curve.TryGetYAnalytic(&c.Ann, &c.Gamma, &xv, &c.D)
	if !inDomain {
		return false, zero
	}
	if coin0 {
		loc.X0, loc.X1 = xv, y
	} else {
		loc.X0, loc.X1 = y, xv
	}
	return true, endSpot(c, loc)
}

// endBalance is the moved coin's value balance after amount is fed (or drawn): zero when the draw drains it,
// 2^256 − 1 past the bracket's ceiling (coin1).
//
// port of UniPoolPairSweepPlan._endBalance.
func endBalance(c *curve.State, coin0 bool, amount *uint256.Int, inverse bool) uint256.Int {
	raw := c.Reserve1
	if coin0 {
		raw = c.Reserve0
	}
	if inverse {
		if !amount.Lt(&raw) {
			return zero
		}
		raw = fp.Sub(&raw, amount)
	} else {
		raw = fp.Add(&raw, amount)
	}
	if coin0 {
		return fp.Mul(&raw, &c.Precision0)
	}
	// the bracket ceiling is checked before the scale-up
	scaled := fp.Mul(&raw, &c.Precision1)
	hi := fp.Mul(&c.D, &bracketHiMul)
	ceiling := fp.FullMulDiv(&hi, fp.WAD, &c.PriceScale)
	if scaled.Gt(&ceiling) {
		return maxUint256
	}
	return fp.FullMulDiv(&scaled, &c.PriceScale, fp.WAD)
}

// endSpot is the locator's end point's spot price (WAD, coin0/coin1).
//
// port of UniPoolPairSweepPlan._endSpot.
func endSpot(c *curve.State, loc *planLocator) uint256.Int {
	pEnd := curve.GetP(&c.Ann, &c.Gamma, &loc.X0, &loc.X1, &c.D)
	return fp.FullMulDiv(&pEnd, &c.PriceScale, fp.WAD)
}

// planRecord narrows the plan's deciding bounds by one verdict.
//
// port of UniPoolPairSweepPlan._record.
func planRecord(plan *splitPlan, k uint64, ok bool, needIn *uint256.Int) {
	if ok {
		if k > plan.Good {
			plan.Good, plan.GoodNeed = k, *needIn
		}
	} else if k < plan.Bad {
		plan.Bad = k
	}
}

// boundaryFrom is the deciding boundary: the largest count the deciding probes reach, galloped out of k0 and bisected,
// with its positioning input.
//
// port of UniPoolPairSweepPlan._boundaryFrom.
func (x *call) boundaryFrom(ctx *sweepCtx, side uint8, ticks []int32, plan *splitPlan, p *sweepPass, k0 uint64) (
	uint64, uint256.Int) {
	if k0 > plan.Good && k0 < plan.Bad {
		x.probeDet(ctx, side, ticks, plan, p, k0, false)
	}
	var step, k0w uint256.Int
	step.SetOne()
	k0w.SetUint64(k0)
	if plan.Good >= k0 {
		for plan.Good+1 < plan.Bad {
			// c = k0 + step, clamped into (good, bad)
			sum := fp.Add(&k0w, &step)
			c := ^uint64(0)
			if sum.IsUint64() {
				c = sum.Uint64()
			}
			if c <= plan.Good {
				c = plan.Good + 1
			}
			if c >= plan.Bad {
				c = plan.Bad - 1
			}
			if !x.probeDet(ctx, side, ticks, plan, p, c, true) {
				break
			}
			step.Lsh(&step, 1)
		}
	} else {
		for plan.Good+1 < plan.Bad {
			// c = k0 > step ? k0 - step : 0, clamped into (good, bad)
			var c uint64
			if k0w.Gt(&step) {
				c = k0 - step.Uint64()
			}
			if c <= plan.Good {
				c = plan.Good + 1
			}
			if c >= plan.Bad {
				c = plan.Bad - 1
			}
			if x.probeDet(ctx, side, ticks, plan, p, c, false) {
				break
			}
			step.Lsh(&step, 1)
		}
	}
	for subIdx(plan.Bad, plan.Good) > 1 {
		x.probeDet(ctx, side, ticks, plan, p, plan.Good+(plan.Bad-plan.Good)/2, false)
	}
	return plan.Good, plan.GoodNeed
}

// probeDet runs one deciding probe at k and records it: a quick miss without positioning, or the reachability
// predicate positioned cold (the first and last counts) or on the canonical point (the others).
//
// port of UniPoolPairSweepPlan._probeDet.
func (x *call) probeDet(ctx *sweepCtx, side uint8, ticks []int32, plan *splitPlan, p *sweepPass, k uint64,
	quick bool) bool {
	// a miss decided without positioning is the same miss at the last count too
	if quick && k >= 2 && !plan.Inverse && x.missesPastGood(ctx, side, ticks, plan, p, k) {
		if k < plan.Bad {
			plan.Bad = k
		}
		return false
	}
	// the first and last counts position cold, every other one on its canonical point
	positioned := positionedAt(plan, k)
	if positioned == 1 || (positioned == plan.Count && !plan.Truncated) {
		plan.Memo = curve.Bracket{}
	} else {
		plan.Mode = posSnap
	}
	ok, needIn := x.reachable(ctx, side, ticks, plan, p, k)
	plan.Mode = posSolve
	planRecord(plan, k, ok, &needIn)
	return ok
}

// missesPastGood reports a miss at k decided without positioning: the budget under the good count's need past its
// full fills, or a curve end stopping short of B_k.
//
// port of UniPoolPairSweepPlan._missesPastGood.
func (x *call) missesPastGood(ctx *sweepCtx, side uint8, ticks []int32, plan *splitPlan, p *sweepPass,
	k uint64) bool {
	x.projectTo(ctx, side, ticks, plan, subIdx(k, 1))
	if k == plan.Good+1 {
		need := fp.Add(&plan.CumW[k-2], &plan.GoodNeed)
		if p.InRemaining.Lt(&need) {
			return true
		}
	}
	return x.quickShort(ctx, side, ticks, plan, p, k)
}

// quickShort reports whether the budget left past candidates 0..k−2's full fills provably stops short of B_k.
//
// port of UniPoolPairSweepPlan._quickShort.
func (x *call) quickShort(ctx *sweepCtx, side uint8, ticks []int32, plan *splitPlan, p *sweepPass, k uint64) bool {
	x.projectTo(ctx, side, ticks, plan, subIdx(k, 1))
	funded := plan.CumW[k-2]
	if p.InRemaining.Lt(&funded) {
		return true
	}
	rest := fp.Sub(&p.InRemaining, &funded)
	return stopsShortAt(ctx, &p.Curve, &rest, &plan.Prices[k-1])
}

// reachable is the reachability predicate at count k: the budget covers the first k − 1 candidates' full fills plus
// the curve input positioning the spot at the count positionedAt names (on the inverse walk, the target covers what
// that budget delivers); with that positioning input (zero out of the bracket).
//
// port of UniPoolPairSweepPlan._reachable.
func (x *call) reachable(ctx *sweepCtx, side uint8, ticks []int32, plan *splitPlan, p *sweepPass, k uint64) (bool,
	uint256.Int) {
	x.projectTo(ctx, side, ticks, plan, subIdx(k, 1))
	inRange := true
	var needIn uint256.Int
	// a near candidate the planning curve already lies past needs no positioning
	if k > plan.Near || !plan.NearBehind {
		b := plan.Prices[subIdx(positionedAt(plan, k), 1)]
		needIn, inRange = curveInputToPrice(ctx, &p.Curve, &b, &plan.Memo, plan.Mode)
	}
	if !inRange {
		return false, needIn
	}
	if !plan.Inverse {
		var funded uint256.Int
		if k >= 2 {
			funded = plan.CumW[k-2]
		}
		need := fp.Add(&funded, &needIn)
		return !p.InRemaining.Lt(&need), needIn
	}
	// the inverse walk tests the OUTPUT axis on the same probe sequence
	curveOut, priced := curveOutAt(ctx, p, &needIn)
	if !priced {
		return false, needIn
	}
	var filled uint256.Int
	if k >= 2 {
		filled = plan.CumF[k-2]
	}
	delivered := fp.Add(&filled, &curveOut)
	return !plan.Target.Lt(&delivered), needIn
}

// positionedAt is the count the probe at k positions at: k, or the first count past a near prefix not yet passed.
//
// port of UniPoolPairSweepPlan._positionedAt.
func positionedAt(plan *splitPlan, k uint64) uint64 {
	if k <= plan.Near && !plan.NearBehind {
		return plan.Near + 1
	}
	return k
}

// curveOutAt is the curve's output for a residual net as the sweep prices it: nothing for nothing.
//
// port of UniPoolPairSweepPlan._curveOutAt.
func curveOutAt(ctx *sweepCtx, p *sweepPass, net *uint256.Int) (uint256.Int, bool) {
	if net.IsZero() {
		return zero, true
	}
	return curve.TryGetDy(&p.Curve, ctx.InCoin, ctx.OutCoin, net)
}

// projectTo extends the full-fill projection to count candidates through quoteFillTick under the unbounded flow.
//
// port of UniPoolPairSweepPlan._projectTo.
func (x *call) projectTo(ctx *sweepCtx, side uint8, ticks []int32, plan *splitPlan, count uint64) {
	for plan.Projected < count {
		j := plan.Projected
		x.quoteFillTick(ctx, side, tickAt(ticks, plan.Start+j), &plan.Prices[j], &plan.Proj)
		plan.CumW[j] = fp.Sub(&unboundedFlow, &plan.Proj.InRemaining)
		if plan.Inverse {
			plan.CumF[j] = plan.Proj.Res.TakerOut
		}
		plan.Projected++
	}
}

// quoteFillTick is fillTick's view twin: both sub-buckets' decisions and the pass bookkeeping, no storage write.
//
// port of UniPoolPairSweepPlan._quoteFillTick.
func (x *call) quoteFillTick(ctx *sweepCtx, side uint8, tick int32, b *uint256.Int, p *sweepPass) {
	versions := x.s.Exec[side].load(tick)
	x.quoteSubBucket(&versions, ctx, side, tick, b, p, false)
	x.quoteSubBucket(&versions, ctx, side, tick, b, p, true)
}

// quoteSubBucket is fillSubBucket's view twin: the shared priceSubBucket decisions, then the pass bookkeeping alone
// (the budgets consumed as the fill consumes them, the custody, principal and growth carried on the result).
//
// port of UniPoolPairSweepPlan._quoteSubBucket.
func (x *call) quoteSubBucket(versions *uint256.Int, ctx *sweepCtx, side uint8, tick int32, b *uint256.Int,
	p *sweepPass, isLent bool) {
	var o orderFill
	bucket, f, _ := x.priceSubBucket(versions, ctx, side, tick, b, p, isLent, &o)
	// a sub-bucket filled whole, or empty, fills alike under any flow at or above its cost
	if !f.Filled {
		if !f.Empty {
			p.UnderFilled = true
		}
		return
	}
	if !o.FilledInput.Eq(&o.Combined) {
		p.UnderFilled = true
	}
	custodyDebit, yieldPrincipalFilled, growthBooked, _ := consumeFillBudgets(bucket, &o, p, isLent)
	p.Res.CustodyDebit = fp.Add(&p.Res.CustodyDebit, &custodyDebit)
	p.Res.LentPrincipalFilled = fp.Add(&p.Res.LentPrincipalFilled, &yieldPrincipalFilled)
	p.Res.GrowthBooked = fp.Add(&p.Res.GrowthBooked, &growthBooked)
	p.Res.TakerOut = fp.Add(&p.Res.TakerOut, &o.FilledInput)
	p.InRemaining = fp.Sub(&p.InRemaining, &f.FlowUsed)
	p.Res.MakerFeeReserved = fp.Add(&p.Res.MakerFeeReserved, &o.MakerFee)
}

// curveInputToPrice is the net raw IN input that moves the planning curve's spot to b (zero when already past it), and
// whether b is inside the reconstruction bracket: the fast closed-probe solve warm-started from the memo, else the
// bracketed Illinois solve seeded from it; on the canonical point in POS_SNAP mode.
//
// port of UniPoolPairSweepPlan._curveInputToPrice.
func curveInputToPrice(ctx *sweepCtx, c *curve.State, b *uint256.Int, memo *curve.Bracket, mode uint8) (
	netIn uint256.Int, ok bool) {
	target := targetPwad(b, &c.PriceScale)
	// hoisted range gate: outside the bracket the sweep cannot POSITION the wall
	if !inBracket(ctx, c, &target) {
		return zero, false
	}
	ok = true

	var x0, x1 uint256.Int
	var fastOk bool
	if mode == posSnap {
		fastOk, x0, x1 = tryFastCanonical(ctx, c, memo, &target)
		if fastOk {
			mode = posSolve
		}
	} else {
		fastOk, x0, x1 = tryFastPositioning(ctx, c, memo, &target)
	}
	if !fastOk {
		// TIER 2: the bracketed Illinois solver seeded from the memo, its bracket adopted back into it
		if ctx.PLoPwad.IsZero() {
			setBracketLo(ctx, c)
		}
		if ctx.PHiPwad.IsZero() {
			setBracketHi(ctx, c)
		}
		seedPositioning(ctx, memo, &target)
		adoptBracket(memo, curve.SolvePositioning(&c.Ann, &c.Gamma, &c.D, &target, *memo))
		if ctx.IsToken0Out {
			x0, x1 = memo.Lo, memo.YLo
		} else {
			x0, x1 = memo.Hi, memo.YHi
		}
	}
	if mode != posSolve {
		// the canonical point is a function of the target alone
		if !snap(ctx, c, memo, &target, &x0) {
			return zero, false
		}
		x0, x1 = memo.Lo, memo.YLo
	}

	// the IN coin's value-unit target back to a RAW reserve, diffed against the current reserve (0 if reached)
	if ctx.InCoin == 0 {
		targetRaw0 := fp.Div(&x0, &c.Precision0)
		if targetRaw0.Gt(&c.Reserve0) {
			netIn = fp.Sub(&targetRaw0, &c.Reserve0)
		}
	} else {
		if x1.IsZero() {
			x1 = curve.GetYAnalytic(&c.Ann, &c.Gamma, &x0, &c.D)
		}
		value := fp.FullMulDiv(&x1, fp.WAD, &c.PriceScale)
		targetRaw1 := fp.Div(&value, &c.Precision1)
		if targetRaw1.Gt(&c.Reserve1) {
			netIn = fp.Sub(&targetRaw1, &c.Reserve1)
		}
	}
	return netIn, ok
}

// snap arms the memo with the canonical lattice point of a solve's landing; false when the lattice holds none on the
// clamp side inside the bracket.
//
// port of UniPoolPairSweepPlan._snap.
func snap(ctx *sweepCtx, c *curve.State, memo *curve.Bracket, target, xLanding *uint256.Int) bool {
	ok, x0, x1 := curve.CanonicalPoint(&c.Ann, &c.Gamma, &c.D, target, !ctx.IsToken0Out, xLanding)
	armPoint(memo, &x0, &x1)
	return ok
}

// tryFastCanonical is the fast tier snapped to its canonical point; a hit arms the memo.
//
// port of UniPoolPairSweepPlan._tryFastCanonical.
func tryFastCanonical(ctx *sweepCtx, c *curve.State, memo *curve.Bracket, target *uint256.Int) (bool, uint256.Int,
	uint256.Int) {
	warm := uWarm(c, memo)
	ok, x0, x1 := curve.TryFastCanonical(&c.Ann, &c.Gamma, &c.D, target, !ctx.IsToken0Out, &warm)
	if ok {
		armPoint(memo, &x0, &x1)
	}
	return ok, x0, x1
}

// armPoint arms the memo with a point as a degenerate bracket.
//
// port of UniPoolPairSweepPlan._armPoint.
func armPoint(memo *curve.Bracket, x0, x1 *uint256.Int) {
	memo.Lo = *x0
	memo.Hi = *x0
	memo.YLo = *x1
	memo.YHi = *x1
	memo.PLo = zero
	memo.PHi = zero
}

// tryFastPositioning is the fast tier (EffectiveState.tryFastReconstruct); a hit re-arms the memo as a degenerate
// bracket at the anchored point.
//
// port of UniPoolPairSweepPlan._tryFastPositioning.
func tryFastPositioning(ctx *sweepCtx, c *curve.State, memo *curve.Bracket, target *uint256.Int) (bool, uint256.Int,
	uint256.Int) {
	warm := uWarm(c, memo)
	ok, x0, x1, price := curve.TryFastReconstruct(&c.Ann, &c.Gamma, &c.D, target, !ctx.IsToken0Out, &warm)
	if !ok {
		return false, zero, zero
	}
	memo.Lo, memo.Hi = x0, x0
	memo.PLo, memo.PHi = price, price
	memo.YLo, memo.YHi = x1, x1
	return true, x0, x1
}

// uWarm is the fast tier's warm start: the memo's root product when armed, else the live on-curve balance product in
// value units when every factor is in range; zero (cold) otherwise.
//
// port of UniPoolPairSweepPlan._uWarm.
func uWarm(c *curve.State, memo *curve.Bracket) uint256.Int {
	// memo products are on-curve, so bounded by the curve domain
	if !memo.Lo.IsZero() && !memo.YLo.IsZero() {
		return fp.Mul(&memo.Lo, &memo.YLo)
	}
	p0, p1 := &c.Precision0, &c.Precision1
	// p0 != 0 && p1 != 0 && priceScale != 0 && priceScale <= 1e45 && reserve0 <= 1e33 / p0 && reserve1 <= 1e33 / p1
	if p0.IsZero() || p1.IsZero() || c.PriceScale.IsZero() || c.PriceScale.Gt(&warmPriceScaleCap) {
		return zero
	}
	if cap0 := fp.Div(&warmBalanceCap, p0); c.Reserve0.Gt(&cap0) {
		return zero
	}
	if cap1 := fp.Div(&warmBalanceCap, p1); c.Reserve1.Gt(&cap1) {
		return zero
	}
	scaled := fp.Mul(&c.Reserve1, p1)
	x1v := fp.FullMulDiv(&scaled, &c.PriceScale, fp.WAD)
	if x1v.Gt(&warmBalanceCap) {
		return zero
	}
	// curve.reserve0 * p0 * x1v
	x0v := fp.Mul(&c.Reserve0, p0)
	return fp.Mul(&x0v, &x1v)
}

// The warm start's range caps. Read only.
var (
	warmPriceScaleCap = *uint256.MustFromDecimal("1000000000000000000000000000000000000000000000") // 1e45
	warmBalanceCap    = *uint256.MustFromDecimal("1000000000000000000000000000000000")             // 1e33
)

// seedPositioning assembles a valid solver bracket for target into memo: an end survives only when its recorded price
// sits on its own side of the target and strictly inside the global bracket, else it falls back to the global end.
//
// port of UniPoolPairSweepPlan._seedPositioning.
func seedPositioning(ctx *sweepCtx, memo *curve.Bracket, target *uint256.Int) {
	gLo, gHi := &ctx.BracketLo, &ctx.BracketHi
	// memo.pLo == 0 || memo.pLo > targetPwad || memo.lo <= gLo || memo.lo >= gHi
	if memo.PLo.IsZero() || memo.PLo.Gt(target) || !memo.Lo.Gt(gLo) || !memo.Lo.Lt(gHi) {
		memo.Lo = *gLo
		memo.PLo = ctx.PLoPwad
		memo.YLo = zero // the endpoint moved without a solve: its Newton seed is unknown (cold)
	}
	// memo.pHi == 0 || memo.pHi < targetPwad || memo.hi >= gHi || memo.hi <= gLo
	if memo.PHi.IsZero() || memo.PHi.Lt(target) || !memo.Hi.Lt(gHi) || !memo.Hi.Gt(gLo) {
		memo.Hi = *gHi
		memo.PHi = ctx.PHiPwad
		memo.YHi = zero
	}
}

// adoptBracket copies the tier-2 solver's returned bracket into the memo, field by field.
//
// port of UniPoolPairSweepPlan._adoptBracket: its nine fields are curve.Bracket's.
func adoptBracket(memo *curve.Bracket, solved curve.Bracket) {
	*memo = solved
}

// setBracketLo writes the bracket's lower end and its price into ctx.
//
// port of UniPoolPairSweepPlan._setBracketLo.
func setBracketLo(ctx *sweepCtx, c *curve.State) {
	ctx.BracketLo, _, ctx.PLoPwad = curve.BracketLo(&c.Ann, &c.Gamma, &c.D)
}

// setBracketHi writes the bracket's upper end and its price into ctx.
//
// port of UniPoolPairSweepPlan._setBracketHi.
func setBracketHi(ctx *sweepCtx, c *curve.State) {
	ctx.BracketHi, _, ctx.PHiPwad = curve.BracketHi(&c.Ann, &c.Gamma, &c.D)
}

// inBracket reports pLo <= target <= pHi, solving a bracket end only when no certificate places the target past it.
//
// port of UniPoolPairSweepPlan._inBracket.
func inBracket(ctx *sweepCtx, c *curve.State, target *uint256.Int) bool {
	if ctx.CertAbove.IsZero() || target.Lt(&ctx.CertAbove) {
		if ctx.PLoPwad.IsZero() {
			setBracketLo(ctx, c)
		}
		if target.Lt(&ctx.PLoPwad) {
			return false
		}
	}
	if ctx.CertBelow.IsZero() || target.Gt(&ctx.CertBelow) {
		if ctx.PHiPwad.IsZero() {
			setBracketHi(ctx, c)
		}
		if target.Gt(&ctx.PHiPwad) {
			return false
		}
	}
	return true
}

// pastNearEnd reports whether a target inBracket refused lies past the bracket's near end (between the spot and the
// bracket), not its far one.
//
// port of UniPoolPairSweepPlan._pastNearEnd.
func pastNearEnd(ctx *sweepCtx, target *uint256.Int) bool {
	if ctx.IsToken0Out {
		return !ctx.PHiPwad.IsZero() && target.Gt(&ctx.PHiPwad)
	}
	return target.Lt(&ctx.PLoPwad)
}

// insideNearEnd reports whether the planning curve's own price lies inside the bracket's near end.
//
// port of UniPoolPairSweepPlan._insideNearEnd.
func insideNearEnd(ctx *sweepCtx, c *curve.State) bool {
	scaled := fp.Mul(&c.Reserve1, &c.Precision1)
	x1 := fp.FullMulDiv(&scaled, &c.PriceScale, fp.WAD)
	x0 := fp.Mul(&c.Reserve0, &c.Precision0)
	pCurve := curve.GetP(&c.Ann, &c.Gamma, &x0, &x1, &c.D)
	if ctx.IsToken0Out {
		return !pCurve.Gt(&ctx.PHiPwad)
	}
	return !pCurve.Lt(&ctx.PLoPwad)
}

// beyondReach reports whether target lies past the whole budget's own curve end by the stop-short margin.
//
// port of UniPoolPairSweepPlan._beyondReach.
func beyondReach(ctx *sweepCtx, target *uint256.Int) bool {
	if ctx.IsToken0Out {
		end := &ctx.CertAbove
		// end != 0 && targetPwad < end && end - targetPwad > end / STOP_SHORT_MARGIN_DIV
		if end.IsZero() || !target.Lt(end) {
			return false
		}
		gap := fp.Sub(end, target)
		margin := fp.Div(end, &stopShortMarginDiv)
		return gap.Gt(&margin)
	}
	end := &ctx.CertBelow
	// end != 0 && targetPwad > end && targetPwad - end > end / STOP_SHORT_MARGIN_DIV
	if end.IsZero() || !target.Gt(end) {
		return false
	}
	gap := fp.Sub(target, end)
	margin := fp.Div(end, &stopShortMarginDiv)
	return gap.Gt(&margin)
}

// liveCert writes the near side's certificate: the spot's own target, when the planning curve is the residual's solve
// and its point sits inside the bracket by the margin.
//
// port of UniPoolPairSweepPlan._liveCert.
func liveCert(ctx *sweepCtx, p *sweepPass) {
	c := &p.Curve
	if p.ReserveD.IsZero() || !p.ReserveD.Eq(&c.D) || ctx.Spot0.IsZero() || ctx.Spot0.Eq(&maxUint256) {
		return
	}
	x0 := fp.Mul(&c.Reserve0, &c.Precision0)
	scaled := fp.Mul(&c.Reserve1, &c.Precision1)
	x1 := fp.FullMulDiv(&scaled, &c.PriceScale, fp.WAD)
	floor := curve.BracketFloor(&c.Gamma, &c.D)
	// in-path targets lie past spot0 in the travel direction: its own target bounds them on the near side
	spotTarget := targetPwad(&ctx.Spot0, &c.PriceScale)
	if ctx.IsToken0Out {
		hi := fp.Mul(&c.D, &bracketHiMul)
		margin := fp.Div(&hi, &certMarginDiv)
		bound := fp.Sub(&hi, &margin)
		if !x0.Gt(&bound) {
			fm := fp.Div(&floor, &certMarginDiv)
			fb := fp.Add(&floor, &fm)
			if !x1.Lt(&fb) {
				ctx.CertBelow = spotTarget
			}
		}
	} else {
		dl := fp.Div(&c.D, &bracketLoDiv)
		lo := fp.Max(&dl, &floor)
		margin := fp.Div(&lo, &certMarginDiv)
		bound := fp.Add(&lo, &margin)
		if !x0.Lt(&bound) {
			ctx.CertAbove = spotTarget
		}
	}
}

// clampToBound clamps a candidate price to the sweep's bound: a falling sweep floors at it, a rising one caps at it.
//
// port of UniPoolPairSweepPlan._clampToBound.
func clampToBound(ctx *sweepCtx, targetPrice *uint256.Int) uint256.Int {
	if ctx.IsToken0Out {
		if targetPrice.Lt(&ctx.BoundPrice) {
			return ctx.BoundPrice
		}
		return *targetPrice
	}
	if targetPrice.Gt(&ctx.BoundPrice) {
		return ctx.BoundPrice
	}
	return *targetPrice
}
