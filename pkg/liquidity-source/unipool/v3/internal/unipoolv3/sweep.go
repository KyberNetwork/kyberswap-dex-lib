//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/execmath"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/supplyindex"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tickmath"
)

// The port of UniPoolPairSweep: the swap's wall sweep, its fills, budgets and caps, and the curve residual; plus the swap-reached
// UniPoolPairState._burnSupplyShares and UniPoolPairUtils._debtBookedOn. The quote twins' helpers reached by no swap
// (_parkDeliveryBudgets, _outToInUp) and the test seams are not ported; the events (State._emitOrderFilled,
// _emitFillLedgers, _tagSharesSync: logs and the SYNC_DIRTY transient slot) are not modelled, none of them can revert.
// fillAtTick, the deployed per-tick twin no swap reaches, is ported unexported as the state-unit oracle of the fill.
//
// The Solidity memory structs (Ctx, Pass, OrderFill, …) are Go structs passed by pointer where an internal call
// shares them, and by value across UniPoolPairSweepPlan.planSplit, a public library function whose arguments the ABI
// copies. A storage pointer (`ExecBucket storage`) is a pointer into the state's grid, never held across an insertion
// into the same grid. No `unchecked` block but _targetPwad's high word: every other operator is checked.

// hardMaxFillTicks is UniPoolPairConstants.HARD_MAX_FILL_TICKS, the largest tick cap a
// swap passes: the walk's buffers hold that many on the stack, a larger cap (a state-unit ladder) allocates.
const hardMaxFillTicks = 64

// The sweep's constants. Read only.
var (
	// unboundedFlow is UNBOUNDED_FLOW, 1 << 200: the projection's flow sentinel.
	unboundedFlow = func() uint256.Int { var z uint256.Int; z.SetOne(); z.Lsh(&z, 200); return z }()
	// stopShortMarginDiv is STOP_SHORT_MARGIN_DIV, 1e6.
	stopShortMarginDiv = word(1_000_000)
	// certMarginDiv is CERT_MARGIN_DIV, 1e6.
	certMarginDiv = word(1_000_000)
	// bracketLoDiv is UniPoolPairEffectiveState.BRACKET_LO_DIV, 64.
	bracketLoDiv = word(64)
	// bracketHiMul is UniPoolPairEffectiveState.BRACKET_HI_MUL, 4.
	bracketHiMul = word(4)
	// uint16Max is type(uint16).max, _lentValueCharge's per-fill ceil allowance.
	uint16Max = word(65_535)
	// twoBps is 2 * BPS, _headroomGrowthCap's two-unit margin.
	twoBps = word(20_000)
)

// sweepResult is UniPoolPairSweep.SweepResult.
type sweepResult struct {
	TakerOut, ResidualNetIn, ResidualOut, MakerFeeReserved uint256.Int
	CustodyDebit, LentPrincipalFilled, GrowthBooked        uint256.Int // quote-only, zero on the swap
	Plan                                                   uint64
	WalkEnd                                                uint256.Int
}

// sweepPass is UniPoolPairSweep.Pass: the single mutable pass state.
type sweepPass struct {
	InRemaining     uint256.Int
	DeadBudget      uint256.Int
	LentBudget      uint256.Int
	SurplusBudget   uint256.Int
	FrontBudget     uint256.Int
	CapacityBudget  uint256.Int
	UncountedBudget uint256.Int
	CountedLent     uint256.Int
	Headroom        uint256.Int
	UnbookedBudget  uint256.Int
	ReceivableRoom  uint256.Int
	FrontCredit     uint256.Int
	LendBorrowBps   uint256.Int
	Curve           curve.State
	ReserveD        uint256.Int
	Res             sweepResult
	FrontBooked     uint256.Int
	UnderFilled     bool
}

// sweepCtx is UniPoolPairSweep.Ctx: the per-sweep context. InCoin and OutCoin are 0 or 1.
type sweepCtx struct {
	IsToken0Out           bool
	InCoin, OutCoin       uint8
	Spot0                 uint256.Int
	BoundPrice            uint256.Int
	BracketLo, BracketHi  uint256.Int
	PLoPwad, PHiPwad      uint256.Int
	Precision0            uint256.Int
	Precision1            uint256.Int
	LpSwapFeePipsResolved uint256.Int
	MakerFeeLentPips      uint256.Int
	MakerFeeNonLentPips   uint256.Int
	MinResidual           uint256.Int
	Grid                  TickGrid
	PlanHint              uint64
	CertAbove, CertBelow  uint256.Int
	Anchored              bool
}

// orderFill is UniPoolTypes.OrderFill: one sub-bucket fill's working amounts.
type orderFill struct {
	YieldShares     uint256.Int
	YieldValue      uint256.Int
	FixedResting    uint256.Int
	Combined        uint256.Int
	FilledInput     uint256.Int
	MakerOutput     uint256.Int
	MakerFee        uint256.Int
	FixedFilled     uint256.Int
	YieldFilled     uint256.Int
	SharesConsumed  uint256.Int
	CustodyDebit    uint256.Int
	FlippedProceeds uint256.Int
	KeptProceeds    uint256.Int
}

// wallFillSplit is UniPoolPairSweep.WallFill: one wall fill's amount split.
type wallFillSplit struct {
	FilledInput uint256.Int
	MakerOutput uint256.Int
	FlowUsed    uint256.Int
}

// subBucketFill is UniPoolPairSweep.SubBucketFill: one sub-bucket fill's decisions.
type subBucketFill struct {
	Version       uint64 // uint232, a 60-bit leg
	Empty         bool
	Filled        bool
	FullyConsumed bool
	Closed        bool
	Fresh         bool
	Factor        uint256.Int
	NewFactor     uint256.Int
	FlowUsed      uint256.Int
}

// unitGrid is the state's tick grid as package tickmath takes it.
func unitGrid(g TickGrid) tickmath.Grid {
	return tickmath.Grid{LnBase: g.LnBase, MinTick: g.MinTick, MaxTick: g.MaxTick, RangeSize: g.RangeSize}
}

// otherSide is the side index across from side.
func otherSide(side uint8) uint8 { return 1 - side }

// tickAt is the memory array read ticks[i], Panic(0x32) past its length as Solidity's bounds check reverts.
func tickAt(ticks []int32, i uint64) int32 {
	if i >= uint64(len(ticks)) {
		revert.Throw(revert.Panic(revert.PanicArrayIndex))
	}
	return ticks[i]
}

// sweep fills the better-priced resting walls of the OUT grid at their static B (the stale prefix, then the in-path
// walls the split plan picks) on the taker's net budget, and prices the rest on the curve; it writes the fills into the
// state and returns the result the swap commits.
//
// port of UniPoolPairSweep.sweep; lpSwapFeePips is the uint256 lpSwapFeePipsResolved the
// swap passes (s.lpSwapFeePips, a uint24).
func (x *call) sweep(isToken0Out bool, net, boundPrice *uint256.Int, maxFillTicks uint64, lpSwapFeePips uint32,
	planHint uint64) sweepResult {
	// the crossed exec grid is the taker OUT side (== the maker INPUT side)
	side := sideOf(isToken0Out)
	var ctx sweepCtx
	var p sweepPass
	var buf [hardMaxFillTicks]int32
	fee := word(uint64(lpSwapFeePips))
	ticks, nTicks := x.preparePass(side, isToken0Out, net, boundPrice, maxFillTicks, &fee, &ctx, &p, buf[:])
	ctx.PlanHint = planHint

	if nTicks != 0 {
		x.runFillLoop(&ctx, side, ticks, nTicks, &p)
		// State._emitFillLedgers when takerOut != residualOut: events only
	}

	if !p.InRemaining.IsZero() {
		advanceFinalResidual(&ctx, &p)
	}

	if ctx.Anchored && !p.Res.ResidualNetIn.IsZero() {
		p.Res.WalkEnd = curve.WalkEndSpot(&p.Curve, isToken0Out)
	}
	return p.Res
}

// fillAtTick fills the one wall at tick at its static B from an external counterparty's net budget, wherever the spot
// sits: the per-tick fill of the sweep, off-curve. No swap reaches it; it answers the fill's state-unit files.
//
// port of UniPoolPairSweep.fillAtTick; lpSwapFeePips is its uint256 lpSwapFeePipsResolved.
func (x *call) fillAtTick(isToken0Out bool, tick int32, net *uint256.Int, lpSwapFeePips uint32) (takerOut, netUsed,
	makerFee uint256.Int) {
	// domain-validate the tick BEFORE the side short-circuits
	b := tickmath.PriceAtTick(tick, unitGrid(x.s.Pair.TickGrid))
	side := sideOf(isToken0Out)
	var ctx sweepCtx
	var p sweepPass
	fee := word(uint64(lpSwapFeePips))
	if !x.prepareTickFill(side, isToken0Out, net, &fee, &ctx, &p) {
		return zero, zero, zero
	}
	x.fillTick(&ctx, side, tick, &b, &p)
	// State._emitFillLedgers when takerOut != 0: events only
	takerOut = p.Res.TakerOut
	netUsed = fp.Sub(net, &p.InRemaining)
	makerFee = p.Res.MakerFeeReserved
	return takerOut, netUsed, makerFee
}

// prepareTickFill builds fillAtTick's context and delivery budgets; false on the zero-escrow or zero-budget
// short-circuit.
//
// port of UniPoolPairSweep._prepareTickFill.
func (x *call) prepareTickFill(side uint8, isToken0Out bool, net, lpSwapFeePips *uint256.Int, ctx *sweepCtx,
	p *sweepPass) bool {
	return x.prepareFillContext(side, isToken0Out, net, lpSwapFeePips, ctx, p) && x.prepareDeliveryBudgets(side, ctx, p)
}

// prepareFillContext fills the context's direction, precisions and fee rate and the pass's budget; false when no order
// escrow rests on the side.
//
// port of UniPoolPairSweep._prepareFillContext.
func (x *call) prepareFillContext(side uint8, isToken0Out bool, net, lpSwapFeePips *uint256.Int, ctx *sweepCtx,
	p *sweepPass) bool {
	ctx.IsToken0Out = isToken0Out
	if isToken0Out {
		ctx.InCoin, ctx.OutCoin = 1, 0
	} else {
		ctx.InCoin, ctx.OutCoin = 0, 1
	}
	ctx.Precision0 = word(x.s.Pair.Precision0)
	ctx.Precision1 = word(x.s.Pair.Precision1)
	ctx.LpSwapFeePipsResolved = *lpSwapFeePips
	p.InRemaining = *net
	// zero-order-escrow short-circuit
	return !x.s.Token[side].OrderBalance.IsZero()
}

// prepareDeliveryBudgets reads the side's delivery budgets (sweepBudgets), resolves the lent capacity budget (lifted,
// zero, or the exit room with its booking rooms) and the wall-pricing fields; false when both delivery budgets are
// zero.
//
// port of UniPoolPairSweep._prepareDeliveryBudgets.
func (x *call) prepareDeliveryBudgets(side uint8, ctx *sweepCtx, p *sweepPass) bool {
	var receivableRoom uint256.Int
	p.DeadBudget, p.LentBudget, p.SurplusBudget, p.FrontBudget, p.CapacityBudget, receivableRoom = x.sweepBudgets(side)
	if p.DeadBudget.IsZero() && p.LentBudget.IsZero() {
		return false
	}
	pr := &x.s.Pair
	p.LendBorrowBps = word(uint64(pr.LendBorrowBps))
	if !p.LentBudget.IsZero() {
		switch {
		case p.LendBorrowBps.IsZero():
			if x.withinSideCap(side) {
				p.CapacityBudget = maxUint256
			} else {
				p.CapacityBudget = zero
			}
		case x.debtBookedOn(ctx.IsToken0Out):
			// a loan of this token booked earlier in this transaction: the lent sub-buckets stay resting
			p.CapacityBudget = zero
		default:
			// round DOWN (favour the pool): a lower bound of the exit room, enough to decide the lift
			lifted := fp.FullMulDiv(&p.CapacityBudget, fp.BPS, &p.LendBorrowBps)
			charge := x.lentValueCharge(side, &p.LendBorrowBps)
			if !lifted.Lt(&charge) {
				p.CapacityBudget = maxUint256
			} else {
				borrowLimitBps := word(uint64(pr.BorrowLimitBps))
				p.CapacityBudget, p.UncountedBudget, p.CountedLent, p.Headroom = x.lentExitRoom(side,
					&borrowLimitBps, &p.LendBorrowBps)
				p.UnbookedBudget = p.SurplusBudget
				p.ReceivableRoom = receivableRoom
				// if (front < 0) p.frontCredit = uint256(-front): negated only when negative, inside int128
				front := &x.s.Token[side].FrontedYield
				if front.Sign() < 0 {
					p.FrontCredit = fp.Neg(front)
				}
			}
		}
	}
	// wall-pricing fields, read past the zero-budget short-circuit
	ctx.MakerFeeLentPips = word(uint64(pr.MakerFeeLentPips))
	ctx.MakerFeeNonLentPips = word(uint64(pr.MakerFeeNonLentPips))
	if ctx.IsToken0Out {
		ctx.MinResidual = pr.MinTokenAmount0
	} else {
		ctx.MinResidual = pr.MinTokenAmount1
	}
	return true
}

// preparePass prepares the sweep: the execution basis and the stale classifier's spot, the fill context, and the
// populated ticks collected from the grid edge (into buf when they fit); nTicks 0 on a short-circuit.
//
// port of UniPoolPairSweep._preparePass.
func (x *call) preparePass(side uint8, isToken0Out bool, net, boundPrice *uint256.Int, maxFillTicks uint64,
	lpSwapFeePips *uint256.Int, ctx *sweepCtx, p *sweepPass, buf []int32) (ticks []int32, nTicks uint64) {
	ctx.BoundPrice = *boundPrice
	// curve legs price on the band execution basis
	spotOk := x.readBasis(isToken0Out, ctx, p)
	if !x.prepareFillContext(side, isToken0Out, net, lpSwapFeePips, ctx, p) {
		return nil, 0
	}
	// an unclassifiable curve skips the wall pass, walls stay resting AND senior
	if !spotOk {
		return nil, 0
	}
	// best-price-first from the grid edge: the stale prefix first, then the in-path region in crossing order
	ctx.Grid = x.s.Pair.TickGrid
	ticks, nTicks = x.collectCrossedTicks(side, !isToken0Out, maxFillTicks, ctx.Grid, buf)
	// the assembly shortens the array to the nTicks entries written
	return ticks[:nTicks], nTicks
}

// readBasis is the pass's one read of the pre-swap curve: the execution basis, the invariant its residual prices on,
// the stale classifier's spot, and whether the basis moved off the raw reserves (anchored).
//
// port of UniPoolPairSweep._readBasis.
func (x *call) readBasis(isToken0Out bool, ctx *sweepCtx, p *sweepPass) bool {
	priceBuy, priceSell := x.previewBand()
	raw := x.sweepCurveState()
	var spotOk bool
	p.Curve, p.ReserveD, spotOk, ctx.Spot0 = x.sweepBasis(&raw, isToken0Out, &priceBuy, &priceSell)
	ctx.Anchored = !p.Curve.Reserve0.Eq(&raw.Reserve0) || !p.Curve.Reserve1.Eq(&raw.Reserve1)
	return spotOk
}

// isStale reports whether a wall at b sits at or past the pass spot against the sweep direction (inclusive).
//
// port of UniPoolPairSweep._isStale.
func isStale(ctx *sweepCtx, b *uint256.Int) bool {
	if ctx.IsToken0Out {
		return !b.Lt(&ctx.Spot0)
	}
	return !b.Gt(&ctx.Spot0)
}

// runFillLoop fills the stale prefix, then the in-path walls the split plan picks: every one but the boundary at the
// unbounded flow, the boundary against the true remaining flow, and the plan's positioning input back into the
// curve residual (priced on the plan's own get_y when the whole book filled).
//
// port of UniPoolPairSweep._runFillLoop.
func (x *call) runFillLoop(ctx *sweepCtx, side uint8, ticks []int32, nTicks uint64, p *sweepPass) {
	grid := unitGrid(ctx.Grid)
	var k uint64
	var b uint256.Int
	for ; k < nTicks; k++ {
		if p.InRemaining.IsZero() {
			return // budget spent: the remaining collected walls stay resting
		}
		b = tickmath.PriceAtTick(tickAt(ticks, k), grid)
		if !isStale(ctx, &b) {
			break
		}
		// the budgets snapshot the ledger before the first fill writes it
		if k == 0 && !x.prepareDeliveryBudgets(side, ctx, p) {
			return
		}
		x.fillTick(ctx, side, tickAt(ticks, k), &b, p)
	}
	if k == nTicks || p.InRemaining.IsZero() {
		return
	}

	if !x.planCleared(ctx, side, &b, k, p) {
		return
	}
	// planSplit is a public library function: ctx and p reach it as ABI copies
	kStar, posInput, yFinal, netFinal := x.planSplit(*ctx, side, ticks, k, nTicks, *p)
	if kStar == 0 {
		return
	}
	p.Res.Plan = kStar
	trueBudget := p.InRemaining
	// flow sentinel: pre-boundary fills reproduce the projection's UNBOUNDED_FLOW exactly
	p.InRemaining = unboundedFlow
	for j := uint64(0); j+1 < kStar; j++ {
		x.fillTickAtB(ctx, side, tickAt(ticks, k+j), p)
	}
	// p.inRemaining = trueBudget - (UNBOUNDED_FLOW - p.inRemaining) - posInput
	used := fp.Sub(&unboundedFlow, &p.InRemaining)
	rest := fp.Sub(&trueBudget, &used)
	p.InRemaining = fp.Sub(&rest, &posInput)
	x.fillTickAtB(ctx, side, tickAt(ticks, k+kStar-1), p)
	p.InRemaining = fp.Add(&p.InRemaining, &posInput)
	// the plan solved this very residual's get_y on p.reserveD: the leg prices on that solve
	if !yFinal.IsZero() && p.InRemaining.Eq(&netFinal) {
		applyCurveSegmentAtY(ctx, p, &netFinal, &yFinal)
	}
}

// applyCurveSegmentAtY is applyCurveSegment on the get_y the plan solved for this leg on p.reserveD.
//
// port of UniPoolPairSweep._applyCurveSegmentAtY.
func applyCurveSegmentAtY(ctx *sweepCtx, p *sweepPass, net, y *uint256.Int) {
	outAmt, ok := curve.TryDyAtY(&p.Curve, ctx.InCoin, ctx.OutCoin, net, y) // DOWN
	if !ok {
		revert.Throw(revert.ErrUniPoolPairInsufficientSwapLiquidity)
	}
	advanceCurve(ctx, p, net, &outAmt)
}

// planCleared runs the split plan's two early exits: a budget whose curve end stops short of the first in-path B
// (skipped for a hint of kStar >= 1), and an empty stale prefix's budget read finding nothing to deliver.
//
// port of UniPoolPairSweep._planCleared.
func (x *call) planCleared(ctx *sweepCtx, side uint8, startPrice *uint256.Int, start uint64, p *sweepPass) bool {
	if ctx.PlanHint < 2 && stopsShort(ctx, p, startPrice) {
		return false
	}
	// the projection reads the delivery budgets: a stale fill has read them, so an empty prefix reads them here
	return start != 0 || x.prepareDeliveryBudgets(side, ctx, p)
}

// stopsShort reports whether the whole remaining budget, spent on the planning curve, ends short of b by more than
// b's margin; a priced end inside the bracket by the margin is recorded as a certificate on ctx.
//
// port of UniPoolPairSweep._stopsShort.
func stopsShort(ctx *sweepCtx, p *sweepPass, b *uint256.Int) bool {
	short, x0, x1, pEnd := stopsShortEnd(ctx, &p.Curve, &p.InRemaining, b)
	if short || pEnd.IsZero() {
		return short
	}
	// a solved point of the planning curve inside the bracket by the margin bounds that end's price
	c := &p.Curve
	floor := curve.BracketFloor(&c.Gamma, &c.D)
	if ctx.InCoin == 1 {
		// lo = max(c.d / BRACKET_LO_DIV, floor); if (x0 >= lo + lo / CERT_MARGIN_DIV) ctx.certAbove = pEnd
		dl := fp.Div(&c.D, &bracketLoDiv)
		lo := fp.Max(&dl, &floor)
		margin := fp.Div(&lo, &certMarginDiv)
		bound := fp.Add(&lo, &margin)
		if !x0.Lt(&bound) {
			ctx.CertAbove = pEnd
		}
	} else {
		// hi = c.d * BRACKET_HI_MUL; if (x0 <= hi - hi / CERT_MARGIN_DIV && x1 >= floor + floor / CERT_MARGIN_DIV)
		hi := fp.Mul(&c.D, &bracketHiMul)
		margin := fp.Div(&hi, &certMarginDiv)
		bound := fp.Sub(&hi, &margin)
		if !x0.Gt(&bound) {
			fm := fp.Div(&floor, &certMarginDiv)
			fb := fp.Add(&floor, &fm)
			if !x1.Lt(&fb) {
				ctx.CertBelow = pEnd
			}
		}
	}
	return short
}

// stopsShortAt is stopsShort's verdict for a budget other than the pass's.
//
// port of UniPoolPairSweep._stopsShortAt.
func stopsShortAt(ctx *sweepCtx, c *curve.State, budget, b *uint256.Int) bool {
	short, _, _, _ := stopsShortEnd(ctx, c, budget, b)
	return short
}

// stopsShortEnd prices the planning curve's end for the whole budget (one raw unit past it) and reports whether it
// stops short of b by more than b's margin, with the end point (zero when the bracket's caps or get_y refuse it).
//
// port of UniPoolPairSweep._stopsShortEnd.
func stopsShortEnd(ctx *sweepCtx, c *curve.State, budget, b *uint256.Int) (short bool, x0, x1, pEnd uint256.Int) {
	var xIn uint256.Int
	{
		// rawIn = (ctx.inCoin == 0 ? c.reserve0 : c.reserve1) + budget + 1
		reserve := &c.Reserve0
		if ctx.InCoin != 0 {
			reserve = &c.Reserve1
		}
		rawIn := fp.Add(reserve, budget)
		rawIn = fp.AddU(&rawIn, 1)
		if ctx.InCoin == 0 {
			xIn = fp.Mul(&rawIn, &c.Precision0)
		} else {
			// the bracket ceiling is checked before the scale-up
			scaled := fp.Mul(&rawIn, &c.Precision1)
			hi := fp.Mul(&c.D, &bracketHiMul)
			ceiling := fp.FullMulDiv(&hi, fp.WAD, &c.PriceScale)
			if scaled.Gt(&ceiling) {
				return false, zero, zero, zero
			}
			xIn = fp.FullMulDivUp(&scaled, &c.PriceScale, fp.WAD)
		}
	}
	// outside the bracket's caps, or where get_y refuses the end state, the solve decides
	lo := fp.Div(&c.D, &bracketLoDiv)
	if xIn.Lt(&lo) {
		return false, zero, zero, zero
	}
	hi := fp.Mul(&c.D, &bracketHiMul)
	if xIn.Gt(&hi) {
		return false, zero, zero, zero
	}
	xOut, inDomain := curve.TryGetYAnalytic(&c.Ann, &c.Gamma, &xIn, &c.D)
	if !inDomain {
		return false, zero, zero, zero
	}
	if ctx.InCoin == 0 {
		x0, x1 = xIn, xOut
	} else {
		x0, x1 = xOut, xIn
	}
	pEnd = curve.GetP(&c.Ann, &c.Gamma, &x0, &x1, &c.D)
	target := targetPwad(b, &c.PriceScale)
	margin := fp.Div(&target, &stopShortMarginDiv)
	if ctx.InCoin == 0 {
		// pEnd_ < target && target - pEnd_ > target / STOP_SHORT_MARGIN_DIV
		if pEnd.Lt(&target) {
			gap := fp.Sub(&target, &pEnd)
			short = gap.Gt(&margin)
		}
	} else if pEnd.Gt(&target) {
		// pEnd_ > target && pEnd_ - target > target / STOP_SHORT_MARGIN_DIV
		gap := fp.Sub(&pEnd, &target)
		short = gap.Gt(&margin)
	}
	return short, x0, x1, pEnd
}

// priceSubBucket makes every decision one sub-bucket fill makes, writing nothing: the versioned bucket read, the
// priced wall, the leg's consumption and both skip guards. bucket is nil where the leg's tag has no OPEN bit (an
// untagged or drained leg: empty, unread).
//
// port of UniPoolPairSweep._priceSubBucket.
func (x *call) priceSubBucket(versions *uint256.Int, ctx *sweepCtx, side uint8, tick int32, b *uint256.Int,
	p *sweepPass, isLent bool, o *orderFill) (bucket *ExecBucket, f subBucketFill, hasPot bool) {
	{
		var tag uint8
		f.Version, tag = leg(versions, tick, isLent)
		// an untagged or drained sub-bucket holds no norm at this version: empty without reading it
		if tag&execmath.SlotOpen == 0 {
			f.Empty = true
			return nil, f, false
		}
		// an OPEN leg is a tick the grid holds
		bucket = &x.s.Exec[side].sub(tick, isLent).Bucket
		hasPot = tag&execmath.SlotPot != 0
		f.Fresh = tag&execmath.SlotFresh != 0
	}
	f.Factor = x.readResting(bucket, side, isLent, hasPot, f.Fresh, o)
	if o.Combined.IsZero() {
		f.Empty = true
		return bucket, f, hasPot
	}

	{
		w := x.wallFill(ctx, bucket, b, o, p, isLent, &f.Factor)
		if w.FilledInput.IsZero() {
			// a resting worth under one raw IN unit at B is valueless to the sweep, like an empty sub-bucket
			worth := outToIn(ctx.IsToken0Out, &o.Combined, b, &ctx.Precision0, &ctx.Precision1)
			f.Empty = worth.IsZero()
			return bucket, f, hasPot
		}
		o.FilledInput = w.FilledInput
		o.MakerOutput = w.MakerOutput
		f.FlowUsed = w.FlowUsed
	}

	// post-fill factor + factor-derived share consumption, BEFORE any storage write
	f.NewFactor, f.FullyConsumed = computeLegConsumption(bucket, o, isLent, &f.Factor)
	// a LENT sub-bucket consumed whole leaves no member resting: its whole custody mirror leaves with the fill
	if isLent && f.FullyConsumed {
		o.CustodyDebit = bucket.custody()
	}
	// SUB-QUANTUM GUARD: a LENT dust fill consuming no whole supply share is skipped
	if isLent && o.SharesConsumed.IsZero() {
		return bucket, f, hasPot
	}

	o.MakerFee = makerFee(ctx, &o.MakerOutput, isLent)
	f.Filled = true
	return bucket, f, hasPot
}

// advanceFinalResidual dumps the whole remaining net budget on the curve as one leg.
//
// port of UniPoolPairSweep._advanceFinalResidual.
func advanceFinalResidual(ctx *sweepCtx, p *sweepPass) {
	net := p.InRemaining
	applyCurveSegment(ctx, p, &net)
}

// applyCurveSegment prices net on the moving curve (on p.reserveD when it holds the current reserves' solve, else a
// fresh one) and advances it; InsufficientSwapLiquidity where the curve refuses.
//
// port of UniPoolPairSweep._applyCurveSegment.
func applyCurveSegment(ctx *sweepCtx, p *sweepPass, net *uint256.Int) {
	if net.IsZero() {
		return
	}
	var outAmt uint256.Int
	var ok bool
	if p.ReserveD.IsZero() {
		outAmt, ok = curve.TryGetDy(&p.Curve, ctx.InCoin, ctx.OutCoin, net)
	} else {
		outAmt, ok = curve.TryGetDyOn(&p.Curve, ctx.InCoin, ctx.OutCoin, net, &p.ReserveD) // DOWN
	}
	if !ok {
		revert.Throw(revert.ErrUniPoolPairInsufficientSwapLiquidity)
	}
	advanceCurve(ctx, p, net, &outAmt)
}

// advanceCurve moves the memory curve and the residual accumulators by one priced leg.
//
// port of UniPoolPairSweep._advanceCurve.
func advanceCurve(ctx *sweepCtx, p *sweepPass, net, outAmt *uint256.Int) {
	if ctx.InCoin == 0 {
		p.Curve.Reserve0 = fp.Add(&p.Curve.Reserve0, net)
		if p.Curve.Reserve1.Gt(outAmt) {
			p.Curve.Reserve1 = fp.Sub(&p.Curve.Reserve1, outAmt)
		} else {
			p.Curve.Reserve1 = zero
		}
	} else {
		p.Curve.Reserve1 = fp.Add(&p.Curve.Reserve1, net)
		if p.Curve.Reserve0.Gt(outAmt) {
			p.Curve.Reserve0 = fp.Sub(&p.Curve.Reserve0, outAmt)
		} else {
			p.Curve.Reserve0 = zero
		}
	}
	// the reserves moved: the solve no longer describes them
	p.ReserveD = zero

	p.InRemaining = fp.Sub(&p.InRemaining, net)
	p.Res.ResidualNetIn = fp.Add(&p.Res.ResidualNetIn, net)
	p.Res.ResidualOut = fp.Add(&p.Res.ResidualOut, outAmt)
	p.Res.TakerOut = fp.Add(&p.Res.TakerOut, outAmt)
}

// computeWallFill nets the remaining flow against one wall at b under its delivery cap: the cap priced first (never the
// flow), the taker- or wall-limited fill, the minimum-residual clamp, the maker's floored output and the zero-proceeds
// guard, and the flow the fill uses. All zero when nothing fills.
//
// port of UniPoolPairSweep._computeWallFill.
func computeWallFill(ctx *sweepCtx, b, inRemaining, deliveryCap, orderResting, factorKeep *uint256.Int) (
	w wallFillSplit) {
	wallCap := fp.Min(orderResting, deliveryCap)
	// round UP: the taker pays at least the exact value of the cap
	capCost := outToInCeil(ctx.IsToken0Out, &wallCap, b, &ctx.Precision0, &ctx.Precision1)
	takerLimited := inRemaining.Lt(&capCost)
	if takerLimited {
		w.FilledInput = inToOut(ctx.IsToken0Out, inRemaining, b, &ctx.Precision0, &ctx.Precision1)
	} else {
		w.FilledInput = wallCap
	}
	// MIN-RESIDUAL clamp (LAST, after every cap)
	{
		minKeep := fp.Max(&ctx.MinResidual, factorKeep)
		residual := fp.Sub(orderResting, &w.FilledInput)
		if !residual.IsZero() && residual.Lt(&minKeep) {
			if orderResting.Gt(&minKeep) {
				w.FilledInput = fp.Sub(orderResting, &minKeep)
			} else {
				w.FilledInput = zero
			}
			takerLimited = false
		}
	}
	if w.FilledInput.IsZero() {
		return w
	}
	// round DOWN: the maker is credited the floor of what it sold at B
	w.MakerOutput = outToIn(ctx.IsToken0Out, &w.FilledInput, b, &ctx.Precision0, &ctx.Precision1)
	// zero-proceeds guard
	if w.MakerOutput.IsZero() {
		w.FilledInput = zero
		return w
	}
	// round UP: a taker-limited fill spends the whole budget, a wall-limited one the ceiling of its value
	switch {
	case takerLimited:
		w.FlowUsed = *inRemaining
	case w.FilledInput.Eq(&wallCap):
		w.FlowUsed = capCost
	default:
		w.FlowUsed = outToInCeil(ctx.IsToken0Out, &w.FilledInput, b, &ctx.Precision0, &ctx.Precision1)
	}
	return w
}

// wallFill prices one sub-bucket's wall through computeWallFill on its leg's delivery cap (the dead budget, or
// lentDeliveryCap) and its factor-domain residual floor.
//
// port of UniPoolPairSweep._wallFill.
func (x *call) wallFill(ctx *sweepCtx, bucket *ExecBucket, b *uint256.Int, o *orderFill, p *sweepPass, isLent bool,
	factor *uint256.Int) wallFillSplit {
	var deliveryCap uint256.Int
	if isLent {
		deliveryCap = lentDeliveryCap(bucket, o, p, factor)
	} else {
		deliveryCap = p.DeadBudget
	}
	factorKeep := execmath.ResidualKeep(&execmath.MinEntryFactor, factor, &o.Combined)
	return computeWallFill(ctx, b, &p.InRemaining, &deliveryCap, &o.Combined, &factorKeep)
}

// growthFundedCap is the largest resting value whose delivered growth still fits fundable; 2^256 − 1 when the funding
// cannot bind.
//
// port of UniPoolPairSweep._growthFundedCap.
func growthFundedCap(orderResting, restingGrowth, fundable *uint256.Int) uint256.Int {
	if restingGrowth.IsZero() || !fundable.Lt(restingGrowth) {
		return maxUint256
	}
	// round DOWN
	return fp.FullMulDiv(fundable, orderResting, restingGrowth)
}

// makerFee is one fill's maker fee: the class share of the mid-rate LP fee on makerOutput, floored twice.
//
// port of UniPoolPairSweep._makerFee.
func makerFee(ctx *sweepCtx, makerOutput *uint256.Int, isLent bool) uint256.Int {
	sharePips := &ctx.MakerFeeNonLentPips
	if isLent {
		sharePips = &ctx.MakerFeeLentPips
	}
	if sharePips.IsZero() || ctx.LpSwapFeePipsResolved.IsZero() || makerOutput.IsZero() {
		return zero
	}
	// makerOutput.fullMulDiv(ctx.lpSwapFeePipsResolved, PIPS).fullMulDiv(sharePips, PIPS)
	lpFee := fp.FullMulDiv(makerOutput, &ctx.LpSwapFeePipsResolved, fp.PIPS)
	return fp.FullMulDiv(&lpFee, sharePips, fp.PIPS)
}

// fillTickAtB is fillTick at the tick's static B.
//
// port of UniPoolPairSweep._fillTickAtB.
func (x *call) fillTickAtB(ctx *sweepCtx, side uint8, tick int32, p *sweepPass) {
	b := tickmath.PriceAtTick(tick, unitGrid(ctx.Grid))
	x.fillTick(ctx, side, tick, &b, p)
}

// fillTick nets the remaining flow against the wall at tick: the non-lent sub-bucket, then the lent one, on the same
// flow and their own delivery budgets; the tick leaves the bitmap once neither rests.
//
// port of UniPoolPairSweep._fillTick.
func (x *call) fillTick(ctx *sweepCtx, side uint8, tick int32, b *uint256.Int, p *sweepPass) {
	restingDead := x.fillSubBucket(ctx, side, tick, b, p, false)
	restingLent := x.fillSubBucket(ctx, side, tick, b, p, true)
	// un-set the shared bitmap bit only once BOTH sub-buckets are empty
	if !restingDead && !restingLent {
		bitmapUnset(&x.s.Exec[side], tickmath.BitmapIndex(tick))
	}
}

// fillSubBucket fills one sub-bucket of the wall at tick under the pass's budgets and flow: the flip of its pot's
// tranche, the ledger legs, then the slot (closed and its version bumped, drained in place, or booked partially and
// rescaled under the floor); it reports whether the sub-bucket still rests at its current version.
//
// port of UniPoolPairSweep._fillSubBucket.
func (x *call) fillSubBucket(ctx *sweepCtx, side uint8, tick int32, b *uint256.Int, p *sweepPass, isLent bool) (
	resting bool) {
	var o orderFill
	g := &x.s.Exec[side]
	versions := g.load(tick)
	bucket, f, hasPot := x.priceSubBucket(&versions, ctx, side, tick, b, p, isLent, &o)
	if f.Empty {
		// a valueless sub-bucket keeps no bitmap bit, pot or not
		return false
	}
	// a FRESH slot has no member
	if !f.Filled {
		return (!f.Fresh && bucket.Count != 0) || (hasPot && !bucket.PotNorm.IsZero())
	}

	// the flip cell's pot re-routes its tranche of the reserved output to the opposite grid at the same tick
	o.KeptProceeds = fp.Add(&o.MakerOutput, &o.MakerFee)
	if hasPot && !bucket.PotNorm.IsZero() {
		reserved := o.KeptProceeds
		o.FlippedProceeds, o.KeptProceeds = x.flipOnFill(bucket, ctx.IsToken0Out, tick, &reserved, f.Fresh)
	}

	x.fillOrderLegs(ctx, side, &o, p, bucket, isLent)

	// a whole consume closes the slot, except a memberless non-lent one whose fill flipped a tranche: it drains in place
	out := otherSide(side)
	switch {
	case f.FullyConsumed && (isLent || o.FlippedProceeds.IsZero() || (!f.Fresh && bucket.Count != 0)):
		f.Closed = true
		// the bump moves the leg to the next version, whose slot is zero; _close writes the retired slot, which the
		// state drops: it works on the words read before the bump
		retired := *bucket
		g.bump(tick, isLent, f.Version)
		x.closeSlot(side, out, &retired, &o.KeptProceeds, &o.CustodyDebit, isLent)
	case f.FullyConsumed:
		// a slot drained FRESH keeps the bit: its plain norm and accumulator stay zero for its reopen
		tag := execmath.SlotDrained
		if f.Fresh {
			tag |= execmath.SlotFresh
		}
		g.setTag(tick, false, tag)
		x.drainSlot(side, out, bucket, &o.KeptProceeds, &o.CustodyDebit, f.Fresh)
	default:
		if f.Fresh {
			// a FRESH pot keeps no proceeds: the fill writes the custody, factor and scale its tag carried
			bucket.writeFreshCustody(&o.CustodyDebit)
			bucket.RemainingFactor, bucket.Scale = fp.ToUint128(&f.NewFactor), 0
			g.setTag(tick, false, execmath.SlotOpen|execmath.SlotPot)
		} else {
			bucket.bookFill(&o.KeptProceeds, &o.CustodyDebit, isLent)
			bucket.RemainingFactor = fp.ToUint128(&f.NewFactor)
		}
		resting = true // a partial fill leaves the bucket populated
	}

	// State._emitOrderFilled: events only
	if resting && f.NewFactor.Lt(&execmath.RescaleFloor) {
		rescaleBucket(bucket, isLent)
	}

	// taker: receives filledInput (OUT token), pays flowUsed (IN token)
	p.Res.TakerOut = fp.Add(&p.Res.TakerOut, &o.FilledInput)
	p.InRemaining = fp.Sub(&p.InRemaining, &f.FlowUsed)
	p.Res.MakerFeeReserved = fp.Add(&p.Res.MakerFeeReserved, &o.MakerFee)
	return resting
}

// lentDeliveryCap is the lent sub-bucket's delivery cap: the lent deliverable plus the front, clamped by the capacity
// headroom (unless the budget is lifted) and by the growth funding.
//
// port of UniPoolPairSweep._lentDeliveryCap.
func lentDeliveryCap(bucket *ExecBucket, o *orderFill, p *sweepPass, factor *uint256.Int) uint256.Int {
	restingPrincipal := execmath.BucketResting(&bucket.OrderYieldPrincipalNorm, factor)
	restingGrowth := fp.ZeroFloorSub(&o.YieldValue, &restingPrincipal)
	deliveryCap := fp.Add(&p.LentBudget, &p.FrontBudget)
	budget := p.CapacityBudget
	if !budget.Eq(&maxUint256) {
		// a growing wall's value tops its principal: its whole consume charges the custody past the principal
		var capacityCap uint256.Int
		if restingGrowth.IsZero() {
			room := fp.Add(&budget, &p.UncountedBudget)
			capacityCap = growthFreeCapacityCap(bucket, &o.YieldValue, &room)
		} else {
			custody := bucket.custody()
			residue := fp.ZeroFloorSub(&custody, &restingPrincipal)
			capacityCap = lentCapacityCap(o, p, &restingGrowth, &residue)
		}
		deliveryCap = fp.Min(&deliveryCap, &capacityCap)
	}
	if !restingGrowth.IsZero() {
		fundable := fp.Add(&p.SurplusBudget, &p.FrontBudget)
		funded := growthFundedCap(&o.Combined, &restingGrowth, &fundable)
		deliveryCap = fp.Min(&deliveryCap, &funded)
	}
	return deliveryCap
}

// exitRoom is the largest counted principal whose exit the side cap admits.
//
// port of UniPoolPairSweep._exitRoom.
func exitRoom(counted, headroom, lendBorrowBps *uint256.Int) uint256.Int {
	lentTerm := fp.FullMulDiv(counted, lendBorrowBps, fp.BPS)
	if !headroom.Lt(&lentTerm) {
		return *counted
	}
	// round UP (favour the pool)
	short := fp.Sub(&lentTerm, headroom)
	shed := fp.FullMulDivUp(&short, fp.BPS, lendBorrowBps)
	return fp.Sub(counted, &shed)
}

// headroomAfter is the token headroom the side cap leaves once counted principal is out.
//
// port of UniPoolPairSweep._headroomAfter.
func headroomAfter(p *sweepPass, counted *uint256.Int) uint256.Int {
	lent := p.CountedLent
	lendBorrowBps := p.LendBorrowBps
	// (p.headroom + lent.zeroFloorSub(counted).fullMulDiv(lendBorrowBps, BPS)).zeroFloorSub(lent.fullMulDiv(…))
	left := fp.ZeroFloorSub(&lent, counted)
	leftTerm := fp.FullMulDiv(&left, &lendBorrowBps, fp.BPS)
	sum := fp.Add(&p.Headroom, &leftTerm)
	lentTerm := fp.FullMulDiv(&lent, &lendBorrowBps, fp.BPS)
	return fp.ZeroFloorSub(&sum, &lentTerm)
}

// bookedGrowth is Claim._bookInterestLeg on the pass's projected ledger: the prepaid credit absorbs the growth first,
// the positive front rises inside the receivable and the headroom; it consumes the pass's booking rooms.
//
// port of UniPoolPairSweep._bookedGrowth.
func bookedGrowth(p *sweepPass, growth, headroom *uint256.Int) (booked, posRise uint256.Int) {
	absorbed := fp.Min(growth, &p.FrontCredit)
	p.FrontCredit = fp.Sub(&p.FrontCredit, &absorbed)
	// posRise_ = min(growth - absorbed, min(p.receivableRoom, headroom))
	rest := fp.Sub(growth, &absorbed)
	room := fp.Min(&p.ReceivableRoom, headroom)
	posRise = fp.Min(&rest, &room)
	p.ReceivableRoom = fp.Sub(&p.ReceivableRoom, &posRise)
	booked = fp.Add(&absorbed, &posRise)
	unbooked := fp.Sub(growth, &posRise)
	p.UnbookedBudget = fp.ZeroFloorSub(&p.UnbookedBudget, &unbooked)
	return booked, posRise
}

// consumeFillBudgets is one fill's pass-budget consumption: the yield leg's principal and growth, the surplus and the
// front funding the growth, the fill's own delivery sub-budget, and on a bound lent pass the capacity charge and the
// front booking it leaves room for. It reads the bucket's norms only.
//
// port of UniPoolPairSweep._consumeFillBudgets.
func consumeFillBudgets(bucket *ExecBucket, o *orderFill, p *sweepPass, isLent bool) (custodyDebit,
	yieldPrincipalFilled, growthBooked, growthPaid uint256.Int) {
	// the yield leg's consumed PRINCIPAL from the norm sibling, capped at the delivered value
	if !o.YieldValue.IsZero() {
		resting := execmath.BucketResting(&bucket.OrderYieldPrincipalNorm, &bucket.RemainingFactor)
		share := fp.FullMulDiv(&resting, &o.YieldFilled, &o.YieldValue)
		yieldPrincipalFilled = fp.Min(&share, &o.YieldFilled)
	}
	growthPaid = fp.Sub(&o.YieldFilled, &yieldPrincipalFilled)
	growthBooked = growthPaid
	unfunded := fp.ZeroFloorSub(&growthPaid, &p.SurplusBudget) // growth the realized surplus cannot fund
	p.SurplusBudget = fp.ZeroFloorSub(&p.SurplusBudget, &growthPaid)
	fronted := fp.Min(&unfunded, &p.FrontBudget)
	p.FrontBudget = fp.Sub(&p.FrontBudget, &fronted)
	// the physical (non-fronted) delivery from the fill's OWN sub-budget
	physicalDraw := fp.ZeroFloorSub(&o.FilledInput, &fronted)
	if isLent {
		p.LentBudget = fp.ZeroFloorSub(&p.LentBudget, &physicalDraw)
	} else {
		p.DeadBudget = fp.ZeroFloorSub(&p.DeadBudget, &physicalDraw)
	}
	// a LENT sub-bucket consumed whole sheds its whole custody mirror
	yieldPrincipalFilled = fp.Max(&yieldPrincipalFilled, &o.CustodyDebit)
	// two-bucket capacity charge, as a hand cancel meets the exit capacity gate
	if isLent && !p.CapacityBudget.Eq(&maxUint256) {
		uncounted := fp.Min(&yieldPrincipalFilled, &p.UncountedBudget)
		p.UncountedBudget = fp.Sub(&p.UncountedBudget, &uncounted)
		counted := fp.Sub(&yieldPrincipalFilled, &uncounted)
		headroom := headroomAfter(p, &counted)
		p.CountedLent = fp.ZeroFloorSub(&p.CountedLent, &counted)
		if !growthPaid.IsZero() {
			var posRise uint256.Int
			growthBooked, posRise = bookedGrowth(p, &growthPaid, &headroom)
			headroom = fp.Sub(&headroom, &posRise)
		}
		p.Headroom = headroom
		p.CapacityBudget = exitRoom(&p.CountedLent, &headroom, &p.LendBorrowBps)
	}
	// principal-exact: the one leg this sub-bucket holds
	custodyDebit = fp.Add(&o.FixedFilled, &yieldPrincipalFilled)
	return custodyDebit, yieldPrincipalFilled, growthBooked, growthPaid
}

// fillOrderLegs writes one fill's ledger legs: the budget consumption and custody debits (with the growth's front
// booking), the lent leg's share release, and the reserved output claim on the OUTPUT side.
//
// port of UniPoolPairSweep._fillOrderLegs.
func (x *call) fillOrderLegs(ctx *sweepCtx, side uint8, o *orderFill, p *sweepPass, bucket *ExecBucket, isLent bool) {
	if o.FilledInput.IsZero() && o.MakerOutput.IsZero() {
		return
	}
	{
		custodyDebit, yieldPrincipalFilled, growthBooked, growthPaid := consumeFillBudgets(bucket, o, p, isLent)
		booked := x.applyFillCustody(side, &growthPaid, &growthBooked, &custodyDebit, &yieldPrincipalFilled)
		p.FrontBooked = fp.Add(&p.FrontBooked, &booked)
		o.CustodyDebit = custodyDebit
	}
	if isLent {
		// SHARES: release the factor-derived consumption
		x.burnSupplyShares(side, &o.SharesConsumed)
		bucket.RestingShares = fp.Sub(&bucket.RestingShares, &o.SharesConsumed)
		// State._tagSharesSync: the SYNC_DIRTY transient slot only
	}
	// RESERVE the maker output + fee on the OUTPUT side
	outputSide := &x.s.Token[sideOf(!ctx.IsToken0Out)]
	outputSide.FillClaimsOwed = fp.Add(&outputSide.FillClaimsOwed, &o.KeptProceeds)
}

// readResting reads one sub-bucket's resting on its own leg (lent: shares valued at the supply index; non-lent: dead
// principal) into o, and returns its factor (zero, unread, when the leg holds no norm).
//
// port of UniPoolPairSweep._readResting.
func (x *call) readResting(bucket *ExecBucket, side uint8, isLent, hasPot, fresh bool, o *orderFill) uint256.Int {
	// a FRESH slot's plain norm is zero and its factor RAY, by its tag
	var norm uint256.Int
	if fresh {
		norm = bucket.PotNorm
	} else {
		norm = bucket.liveNorm(isLent, hasPot)
	}
	if norm.IsZero() {
		return zero
	}
	factor := bucket.RemainingFactor
	if fresh {
		factor = *fp.RAY
	}
	if isLent {
		o.YieldShares = execmath.BucketResting(&norm, &factor)
		o.YieldValue = supplyindex.ToUnderlying(&o.YieldShares, &x.s.Token[side].SupplyIndex)
		o.Combined = o.YieldValue
	} else {
		o.FixedResting = execmath.BucketResting(&norm, &factor)
		o.Combined = o.FixedResting
	}
	return factor
}

// computeLegConsumption is one fill's post-fill factor and, on a lent sub-bucket, the shares it consumes off the
// exact restingShares ledger.
//
// port of UniPoolPairSweep._computeLegConsumption.
func computeLegConsumption(bucket *ExecBucket, o *orderFill, isLent bool, factor *uint256.Int) (newFactor uint256.Int,
	fullyConsumed bool) {
	newFactor, fullyConsumed = execmath.ApplyFill(factor, &o.Combined, &o.FilledInput)
	if !isLent {
		// a sub-bucket holds ONE leg: the whole fill is dead principal
		o.FixedFilled = o.FilledInput
		return newFactor, fullyConsumed
	}
	o.YieldFilled = o.FilledInput
	if fullyConsumed {
		o.SharesConsumed = bucket.RestingShares
	} else {
		norm := bucket.liveNorm(true, false)
		after := execmath.BucketResting(&norm, &newFactor)
		o.SharesConsumed = fp.ZeroFloorSub(&bucket.RestingShares, &after)
	}
	return newFactor, fullyConsumed
}

// inToOut is the OUT-token the IN amount buys at b, rounded down once (widened raw → value first).
//
// port of UniPoolPairSweep._inToOut.
func inToOut(isToken0Out bool, inAmount, b, precision0, precision1 *uint256.Int) uint256.Int {
	if isToken0Out {
		// _saturatingMulWad(inAmount.saturatingMul(precision1), b) / precision0
		widened := fp.SaturatingMul(inAmount, precision1)
		scaled := saturatingMulWad(&widened, b)
		return fp.Div(&scaled, precision0)
	}
	// _saturatingDivWad(inAmount.saturatingMul(precision0), b) / precision1
	widened := fp.SaturatingMul(inAmount, precision0)
	scaled := saturatingDivWad(&widened, b)
	return fp.Div(&scaled, precision1)
}

// outToIn is the IN-token value of filledInput of OUT-token at b, rounded down once.
//
// port of UniPoolPairSweep._outToIn.
func outToIn(isToken0Out bool, filledInput, b, precision0, precision1 *uint256.Int) uint256.Int {
	if isToken0Out {
		widened := fp.SaturatingMul(filledInput, precision0)
		scaled := saturatingDivWad(&widened, b)
		return fp.Div(&scaled, precision1)
	}
	widened := fp.SaturatingMul(filledInput, precision1)
	scaled := saturatingMulWad(&widened, b)
	return fp.Div(&scaled, precision0)
}

// outToInCeil is the IN-token the taker pays for amountOut at b, rounded up once, saturating.
//
// port of UniPoolPairSweep._outToInCeil.
func outToInCeil(isToken0Out bool, amountOut, b, precision0, precision1 *uint256.Int) uint256.Int {
	if isToken0Out {
		widened := fp.SaturatingMul(amountOut, precision0)
		scaled := saturatingDivWadUp(&widened, b)
		return fp.DivUp(&scaled, precision1)
	}
	widened := fp.SaturatingMul(amountOut, precision1)
	scaled := saturatingMulWadUp(&widened, b)
	return fp.DivUp(&scaled, precision0)
}

// saturatingMulWad is floor(a·b/WAD), 2^256 − 1 when it does not fit.
//
// port of UniPoolPairSweep._saturatingMulWad.
func saturatingMulWad(a, b *uint256.Int) uint256.Int {
	// a.saturatingMul(b / WAD).saturatingAdd(a.fullMulDiv(b % WAD, WAD))
	whole := fp.Div(b, fp.WAD)
	hi := fp.SaturatingMul(a, &whole)
	frac := fp.Mod(b, fp.WAD)
	lo := fp.FullMulDiv(a, &frac, fp.WAD)
	return fp.SaturatingAdd(&hi, &lo)
}

// saturatingDivWad is floor(a·WAD/b), 2^256 − 1 when it does not fit.
//
// port of UniPoolPairSweep._saturatingDivWad.
func saturatingDivWad(a, b *uint256.Int) uint256.Int {
	// (a / b).saturatingMul(WAD).saturatingAdd((a % b).fullMulDiv(WAD, b))
	whole := fp.Div(a, b)
	hi := fp.SaturatingMul(&whole, fp.WAD)
	rem := fp.Mod(a, b)
	lo := fp.FullMulDiv(&rem, fp.WAD, b)
	return fp.SaturatingAdd(&hi, &lo)
}

// saturatingMulWadUp is ceil(a·b/WAD), 2^256 − 1 when it does not fit.
//
// port of UniPoolPairSweep._saturatingMulWadUp.
func saturatingMulWadUp(a, b *uint256.Int) uint256.Int {
	whole := fp.Div(b, fp.WAD)
	hi := fp.SaturatingMul(a, &whole)
	frac := fp.Mod(b, fp.WAD)
	lo := fp.FullMulDivUp(a, &frac, fp.WAD)
	return fp.SaturatingAdd(&hi, &lo)
}

// saturatingDivWadUp is ceil(a·WAD/b), 2^256 − 1 when it does not fit.
//
// port of UniPoolPairSweep._saturatingDivWadUp.
func saturatingDivWadUp(a, b *uint256.Int) uint256.Int {
	whole := fp.Div(a, b)
	hi := fp.SaturatingMul(&whole, fp.WAD)
	rem := fp.Mod(a, b)
	lo := fp.FullMulDivUp(&rem, fp.WAD, b)
	return fp.SaturatingAdd(&hi, &lo)
}

// targetPwad is b·WAD/priceScale (a WAD spot to the pre-scale get_p unit), 2^256 − 1 when the source's high-word test
// says the quotient does not fit.
//
// port of UniPoolPairSweep._targetPwad. The unchecked high word is
// mulmod(b, WAD, 2^256 − 1) − b·WAD, which is the 512-bit product's high word H, or H + 1 when H + L >= 2^256 − 1
// (L the low word: then the mulmod wraps once more); computed from the exact product, no MulMod by 2^256 − 1.
func targetPwad(b, priceScale *uint256.Int) uint256.Int {
	h, l := fp.FullMul(b, fp.WAD)
	var notH uint256.Int
	notH.Not(&h)
	if !l.Lt(&notH) {
		h.AddUint64(&h, 1) // unchecked: H < 2^256 − 1 for a product with WAD
	}
	if !h.Lt(priceScale) {
		return maxUint256
	}
	return fp.FullMulDiv(b, fp.WAD, priceScale)
}

// collectCrossedTicks collects the populated ticks of the side's grid from the grid edge, best price first (ascending
// from minTick when rising, descending from maxTick when falling), at most maxFillTicks; into buf when they fit.
//
// port of UniPoolPairSweep._collectCrossedTicks.
func (x *call) collectCrossedTicks(side uint8, rising bool, maxFillTicks uint64, grid TickGrid, buf []int32) (
	ticks []int32, count uint64) {
	// ticks_ = new int24[](maxFillTicks)
	if maxFillTicks <= uint64(len(buf)) {
		ticks = buf[:maxFillTicks]
	} else {
		ticks = make([]int32, maxFillTicks)
	}
	if maxFillTicks == 0 {
		return ticks, 0
	}
	g := unitGrid(grid)
	minTick := tickmath.MinTick(g)
	maxTick := tickmath.MaxTick(g)
	minTickIndex := tickmath.BitmapIndex(minTick)
	maxTickIndex := tickmath.BitmapIndex(maxTick)
	bitmap := &x.s.Exec[side]
	// inverted tick→index map: the rising walk runs down the indices from minTick's, the falling one up from
	// maxTick's; the first search starts where the summaries place it
	var start uint64
	if rising {
		start = searchStart(bitmap, minTickIndex, maxTickIndex, true)
	} else {
		start = searchStart(bitmap, maxTickIndex, minTickIndex, false)
	}
	if start == bitmapNotFound {
		return ticks, 0
	}
	if rising {
		// ASCENDING from the minTick edge: lowest B first
		for count < maxFillTicks {
			index := findLastSet(bitmap, start, maxTickIndex)
			if index == bitmapNotFound {
				break
			}
			found := tickmath.TickFromIndex(index)
			ticks[count] = found
			count++
			if found == maxTick {
				break // can't advance past the top tick
			}
			start = tickmath.BitmapIndex(found + 1)
		}
	} else {
		// DESCENDING from the maxTick edge: highest B first
		for count < maxFillTicks {
			index := findFirstSet(bitmap, start, minTickIndex)
			if index == bitmapNotFound {
				break
			}
			found := tickmath.TickFromIndex(index)
			ticks[count] = found
			count++
			if found == minTick {
				break // can't drop below the bottom tick
			}
			start = tickmath.BitmapIndex(found - 1)
		}
	}
	return ticks, count
}

// sweepCurveState is the Curve V2 pricing state from storage, ramp-aware: the raw pricing reserves and the current
// (ann, gamma, D).
//
// port of UniPoolPairSweep._curveState, identical to UniPoolPairFees._curveState
// (curveState).
func (x *call) sweepCurveState() curve.State {
	ann, gamma, d := x.currentAGammaAndD()
	p := &x.s.Pair
	return curve.State{
		Ann:        ann,
		Gamma:      gamma,
		PriceScale: p.PriceScale,
		D:          d,
		Precision0: word(p.Precision0),
		Precision1: word(p.Precision1),
		Reserve0:   x.s.Token[0].PricingReserve,
		Reserve1:   x.s.Token[1].PricingReserve,
	}
}

// lentExitRoom is the principal room the side cap leaves lent exits, the lent principal past the lend budget, the lent
// total the cap counts and the cap less the gross debt; zero room and headroom past the cap.
//
// port of UniPoolPairSweep._lentExitRoom.
func (x *call) lentExitRoom(side uint8, borrowLimitBps, lendBorrowBps *uint256.Int) (capacity, uncounted, counted,
	headroom uint256.Int) {
	t := &x.s.Token[side]
	reserve := t.PricingReserve
	lent := fp.Add(&t.LentOrderTotal, &t.LentCollatTotal)
	lent = fp.Add(&lent, &t.SupplyBalance)
	lendFactorBps := word(uint64(t.LendFactorBps))
	counted = calcCountedLent(&reserve, &lendFactorBps, &lent)
	front := x.posFront(side)
	gross := fp.Add(&t.TotalBorrowed, &front)
	// round DOWN, as _calcSideCap floors both buckets for the exit gate
	maxBorrowable := calcMaxBorrowable(&reserve, borrowLimitBps, false)
	lentTerm := fp.FullMulDiv(&counted, lendBorrowBps, fp.BPS)
	capTotal := fp.Add(&maxBorrowable, &lentTerm)
	if gross.Gt(&capTotal) {
		return zero, zero, counted, zero
	}
	headroom = fp.Sub(&capTotal, &gross)
	capacity = exitRoom(&counted, &headroom, lendBorrowBps)
	uncounted = fp.Sub(&lent, &counted)
	return capacity, uncounted, counted, headroom
}

// lentValueCharge is an upper bound on what one pass's lent fills charge the capacity budget.
//
// port of UniPoolPairSweep._lentValueCharge.
func (x *call) lentValueCharge(side uint8, lendBorrowBps *uint256.Int) uint256.Int {
	t := &x.s.Token[side]
	lentShares := fp.ZeroFloorSub(&t.TotalSupplyShares, &t.ReserveShares)
	// lentOrderTotal + lentShares.fullMulDivUp(supplyIndex, RAY).fullMulDivUp(BPS, lendBorrowBps) + type(uint16).max
	value := fp.FullMulDivUp(&lentShares, &t.SupplyIndex, fp.RAY)
	value = fp.FullMulDivUp(&value, fp.BPS, lendBorrowBps)
	charge := fp.Add(&t.LentOrderTotal, &value)
	return fp.Add(&charge, &uint16Max)
}

// growthFreeCapacityCap is a growth-free lent wall's fill cap under the capacity room: the room under the value, the
// room when it covers the custody mirror, else one unit under the value.
//
// port of UniPoolPairSweep._growthFreeCapacityCap.
func growthFreeCapacityCap(bucket *ExecBucket, value, room *uint256.Int) uint256.Int {
	if room.Lt(value) {
		return *room
	}
	custody := bucket.custody()
	if !room.Lt(&custody) {
		return *room
	}
	return fp.SubU(value, 1)
}

// lentCapacityCap is the largest fill of a growing lent wall the capacity admits as it admits the same hand cancel;
// 2^256 − 1 when the whole wall fits.
//
// port of UniPoolPairSweep._lentCapacityCap.
func lentCapacityCap(o *orderFill, p *sweepPass, restingGrowth, residue *uint256.Int) uint256.Int {
	principal := fp.Sub(&o.YieldValue, restingGrowth)
	uncounted := p.UncountedBudget
	{
		// the whole consume on _consumeFillBudgets' own arithmetic
		whole := fp.Add(&principal, residue)
		counted := fp.ZeroFloorSub(&whole, &uncounted)
		if !counted.Gt(&p.CapacityBudget) {
			// posRise = min(restingGrowth.zeroFloorSub(p.frontCredit), min(p.receivableRoom, _headroomAfter(p, counted)))
			rising := fp.ZeroFloorSub(restingGrowth, &p.FrontCredit)
			after := headroomAfter(p, &counted)
			room := fp.Min(&p.ReceivableRoom, &after)
			posRise := fp.Min(&rising, &room)
			unbooked := fp.Sub(restingGrowth, &posRise)
			if !unbooked.Gt(&p.UnbookedBudget) {
				return maxUint256
			}
		}
	}
	// any other fill leaves the wall resting, so it sheds no custody residue
	fillCap := fp.SubU(&o.YieldValue, 1)
	room := fp.Add(&p.CapacityBudget, &uncounted)
	// round DOWN: the fill's floored principal share stays within the room
	if room.Lt(&principal) {
		share := fp.FullMulDiv(&room, &o.YieldValue, &principal)
		fillCap = fp.Min(&fillCap, &share)
	}
	unbooked := p.UnbookedBudget
	{
		// limit = p.frontCredit > unbooked ? unbooked : unbooked + p.receivableRoom
		limit := unbooked
		if !p.FrontCredit.Gt(&unbooked) {
			limit = fp.Add(&unbooked, &p.ReceivableRoom)
		}
		// round DOWN, one unit under: limit == 0 ? 0 : (limit - 1).fullMulDiv(o.yieldValue, restingGrowth)
		var growthCap uint256.Int
		if !limit.IsZero() {
			under := fp.SubU(&limit, 1)
			growthCap = fp.FullMulDiv(&under, &o.YieldValue, restingGrowth)
		}
		fillCap = fp.Min(&fillCap, &growthCap)
	}
	headroomCap := headroomGrowthCap(o, p, restingGrowth, &principal)
	return fp.Min(&fillCap, &headroomCap)
}

// headroomGrowthCap is the largest partial fill whose growth the headroom its principal leaves plus the surplus covers.
//
// port of UniPoolPairSweep._headroomGrowthCap.
func headroomGrowthCap(o *orderFill, p *sweepPass, restingGrowth, principal *uint256.Int) (fillCap uint256.Int) {
	lendBorrowBps := p.LendBorrowBps
	uncounted := p.UncountedBudget
	cover := fp.Add(&p.UnbookedBudget, &p.Headroom)
	// room = cover * BPS + uncounted * lendBorrowBps
	coverBps := fp.Mul(&cover, fp.BPS)
	uncountedBps := fp.Mul(&uncounted, &lendBorrowBps)
	room := fp.Add(&coverBps, &uncountedBps)
	// round DOWN, two units under
	if room.Gt(&twoBps) {
		over := fp.Sub(&room, &twoBps)
		growthBps := fp.Mul(restingGrowth, fp.BPS)
		principalBps := fp.Mul(principal, &lendBorrowBps)
		den := fp.Add(&growthBps, &principalBps)
		fillCap = fp.FullMulDiv(&over, &o.YieldValue, &den)
	}
	if uncounted.IsZero() {
		return fillCap
	}
	// round DOWN: up to this fill every principal unit is uncounted
	uncountedFill := maxUint256
	if !principal.IsZero() {
		uncountedFill = fp.FullMulDiv(&uncounted, &o.YieldValue, principal)
	}
	if fillCap.Gt(&uncountedFill) {
		return fillCap
	}
	// round DOWN, one unit under: cover == 0 ? 0 : min(uncountedFill, (cover - 1).fullMulDiv(o.yieldValue, restingGrowth))
	if cover.IsZero() {
		return zero
	}
	under := fp.SubU(&cover, 1)
	coverFill := fp.FullMulDiv(&under, &o.YieldValue, restingGrowth)
	return fp.Min(&uncountedFill, &coverFill)
}

// burnSupplyShares burns shares off the side's total supply shares, saturating at zero.
//
// port of UniPoolPairState._burnSupplyShares.
func (x *call) burnSupplyShares(side uint8, shares *uint256.Int) {
	t := &x.s.Token[side]
	// uint160(uint256(token.totalSupplyShares).zeroFloorSub(shares)): never above the uint160 it came from
	t.TotalSupplyShares = fp.ZeroFloorSub(&t.TotalSupplyShares, shares)
}

// debtBookedOn reports whether a borrow or a loan move booked the side's principal earlier in this transaction.
//
// port of UniPoolPairUtils._debtBookedOn: DEBT_BOOKED_TSLOT is s.Tx.DebtBooked.
func (x *call) debtBookedOn(isToken0 bool) bool {
	if isToken0 {
		return x.s.Tx.DebtBooked[0]
	}
	return x.s.Tx.DebtBooked[1]
}
