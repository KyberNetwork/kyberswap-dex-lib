package unipoolv3

import (
	"sync"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tickmath"
)

// The work of a swap sent with its hint, counted inside the unhinted swap. Not a port: the pair runs one path, this
// counts the other one for gas estimates.
//
// A hint changes two steps of the swap: _planCleared skips its reach check, and planSplit starts its boundary search at
// the hint. Both only read the state and write nothing but their own memory and the work counters. countHinted runs the
// hinted two on copies of what the unhinted two received, right after them, with counters of their own:
//   - when the hinted plan returns the unhinted split, the swap sent with the hint fills the same walls, prices the same
//     curve leg and commits the same state: its work is the unhinted swap's with the two steps' counters swapped;
//   - when it fills as many walls but positions the curve otherwise (one plan prices the residual on the get_y of the
//     whole book, the other positions the spot at the last wall), the hinted swap gives the last wall a flow short of
//     another positioning input and solves its curve leg: hintLastFill checks that the last wall fills alike on both
//     flows, and hintCurveLeg runs both curve legs on copies, which must leave the same pass; their counters are swapped
//     too;
//   - otherwise only a swap run with the hint tells its work (SwapExactInCounted runs it).

// hintStatus is what the count of the hinted path found.
type hintStatus uint8

const (
	hintNotCounted    hintStatus = iota // not asked, or the swap fills fewer walls than asked
	hintCounted                         // the hinted path's counters are in hintCount
	hintOtherBoundary                   // the hinted plan fills as many walls, positioned otherwise: checked further on
	hintSplitDiffers                    // the hinted swap would run otherwise: only a hinted swap tells its work
	hintFailed                          // the hinted path reverts: the pair reverts the swap sent with that hint
)

// hintCount is what the count of the hinted path found: on each path, the counters of the steps the hint changes. When
// the hinted plan positions otherwise, posInput, yFinal and netFinal are its split.
type hintCount struct {
	status                     hintStatus
	unhinted, hinted           planWork
	posInput, yFinal, netFinal uint256.Int
}

// planWork is the part of Work that _planCleared, planSplit and the curve leg count.
type planWork struct {
	plans, boundaries uint32
	steps             curve.Steps
}

func (w *Work) planWork() planWork {
	return planWork{plans: w.Plans, boundaries: w.Boundaries,
		steps: curve.Steps{Newton: w.CurveSteps.Newton, Fast: w.CurveSteps.Fast}}
}

// since is what w counted after was taken.
func (w planWork) since(was planWork) planWork {
	return planWork{plans: w.plans - was.plans, boundaries: w.boundaries - was.boundaries,
		steps: curve.Steps{Newton: w.steps.Newton - was.steps.Newton, Fast: w.steps.Fast - was.steps.Fast}}
}

// addSteps adds a curve leg's steps.
func (w *planWork) addSteps(s *curve.Steps) {
	w.steps.Newton += s.Newton
	w.steps.Fast += s.Fast
}

// swapPlan replaces in w the counters of the unhinted path by those of the hinted one.
func (w *Work) swapPlan(c *hintCount) {
	u, h := &c.unhinted, &c.hinted
	w.Plans = w.Plans - u.plans + h.plans
	w.Boundaries = w.Boundaries - u.boundaries + h.boundaries
	w.CurveSteps.Newton = w.CurveSteps.Newton - u.steps.Newton + h.steps.Newton
	w.CurveSteps.Fast = w.CurveSteps.Fast - u.steps.Fast + h.steps.Fast
}

// hintFault, nil outside tests, runs once the hinted plan returned: a test makes the count revert or panic there, or
// returns the status to take in place of the one found (0 keeps it).
var hintFault func() hintStatus

// memos holds the curve memos of the swaps counting their hinted path, one per swap in progress: the two plans run
// most of the same solves on the same curve, which the second one replays (curve.Memo).
var memos = sync.Pool{New: func() any { return new(curve.Memo) }}

// takeMemo has the solves of the curve c that x counts from here on remembered, for the hinted path to replay.
func (x *call) takeMemo(c *curve.State) {
	x.memo = memos.Get().(*curve.Memo)
	x.memo.Reset(&c.Ann, &c.Gamma, &c.D)
	x.work.CurveSteps.UseMemo(x.memo)
}

// dropMemo gives x's memo back.
func (x *call) dropMemo() {
	x.work.CurveSteps.UseMemo(nil)
	memos.Put(x.memo)
	x.memo = nil
}

// countHinted runs the hinted _planCleared and planSplit of the swap's kStar walls on ctx and p, the copies of what the
// unhinted _planCleared received, and records in x.hinted what they found. was is x.work's counters before the unhinted
// _planCleared; posInput, yFinal and netFinal are the unhinted split. A revert or a panic of the hinted path stops it
// and leaves the swap as it is.
func (x *call) countHinted(ctx *sweepCtx, side uint8, startPrice *uint256.Int, ticks []int32, start, nTicks uint64,
	p *sweepPass, was planWork, kStar uint64, posInput, yFinal, netFinal *uint256.Int) {
	unhinted := x.work.planWork().since(was)
	x.hinted.status = hintFailed
	defer func() {
		if recover() != nil {
			x.hinted.status = hintFailed
		}
	}()
	var work Work
	work.CurveSteps.UseMemo(x.memo)
	h := call{s: x.s, now: x.now, work: &work, planHint: kStar + 1, ownsCells: x.ownsCells}
	// the hinted sweep's context carries the hint from _preparePass on; nothing before _planCleared reads it
	ctx.PlanHint = h.planHint
	if !h.planCleared(ctx, side, startPrice, start, p) {
		x.hinted.status = hintSplitDiffers
		return
	}
	k, pos, y, net := h.planSplit(*ctx, side, ticks, start, nTicks, *p)
	found := hintCount{status: hintCounted, unhinted: unhinted, hinted: work.planWork()}
	switch {
	case k != kStar:
		found.status = hintSplitDiffers
	case !pos.Eq(posInput) || !y.Eq(yFinal) || !net.Eq(netFinal):
		found.status, found.posInput, found.yFinal, found.netFinal = hintOtherBoundary, pos, y, net
	}
	if hintFault != nil {
		if s := hintFault(); s != hintNotCounted {
			found.status = s
		}
	}
	x.hinted = found
}

// hintLastFill checks, before the last wall's fill, that the hinted swap fills the wall at tick alike: on rest less
// the hinted positioning input instead of p's flow (rest less the unhinted one). The hinted swap reverts where that
// subtraction does.
func (x *call) hintLastFill(ctx *sweepCtx, side uint8, tick int32, p *sweepPass, rest *uint256.Int) {
	x.hinted.status = hintFailed
	defer func() {
		if recover() != nil {
			x.hinted.status = hintFailed
		}
	}()
	if rest.Lt(&x.hinted.posInput) {
		return // the hinted swap's p.inRemaining = trueBudget - (UNBOUNDED_FLOW - p.inRemaining) - posInput underflows
	}
	var flow uint256.Int
	flow.Sub(rest, &x.hinted.posInput)
	x.hinted.status = hintSplitDiffers
	if x.fillsAlike(ctx, side, tick, p, &flow) {
		x.hinted.status = hintOtherBoundary
	}
}

// fillsAlike reports whether the wall at tick fills alike on p's flow and on flow: both sub-buckets, the non-lent one
// then the lent one on the budgets it leaves, make the same decisions (priceSubBucket), from which every write of the
// fill follows.
func (x *call) fillsAlike(ctx *sweepCtx, side uint8, tick int32, p *sweepPass, flow *uint256.Int) bool {
	t := x.s.Exec[side].at(tick)
	b := tickmath.PriceAtTick(tick, ctx.Grid)
	pa, pb := *p, *p
	pb.InRemaining = *flow
	for _, sb := range [2]*SubBucket{&t.Dead, &t.Lent} {
		isLent := sb == &t.Lent
		var oa, ob orderFill
		fa := x.priceSubBucket(ctx, side, sb, &b, &pa, isLent, &oa)
		fb := x.priceSubBucket(ctx, side, sb, &b, &pb, isLent, &ob)
		if fa != fb || oa != ob {
			return false
		}
		if fa.Filled {
			consumeFillBudgets(&sb.Bucket, &oa, &pa, isLent)
			consumeFillBudgets(&sb.Bucket, &ob, &pb, isLent)
			pa.InRemaining = fp.Sub(&pa.InRemaining, &fa.FlowUsed)
			pb.InRemaining = fp.Sub(&pb.InRemaining, &fb.FlowUsed)
		}
	}
	return true
}

// hintCurveLeg runs, after the walls, the curve leg of each path on a copy of p: the unhinted one on yFinal and
// netFinal, the hinted one on its own split. They must leave the same pass; their counters are swapped like the plans'.
func (x *call) hintCurveLeg(ctx *sweepCtx, p *sweepPass, yFinal, netFinal *uint256.Int) {
	h := &x.hinted
	h.status = hintFailed
	defer func() {
		if recover() != nil {
			h.status = hintFailed
		}
	}()
	pu, ph := *p, *p
	var su, sh curve.Steps
	su.UseMemo(x.memo)
	sh.UseMemo(x.memo)
	curveLeg(&su, ctx, &pu, yFinal, netFinal)
	curveLeg(&sh, ctx, &ph, &h.yFinal, &h.netFinal)
	if pu != ph {
		h.status = hintSplitDiffers
		return
	}
	h.unhinted.addSteps(&su)
	h.hinted.addSteps(&sh)
	h.status = hintCounted
}

// curveLeg is the curve leg after the walls as runFillLoop and sweep run it: on the plan's get_y when the plan priced
// this very residual, then the rest solved.
func curveLeg(steps *curve.Steps, ctx *sweepCtx, p *sweepPass, yFinal, netFinal *uint256.Int) {
	if !yFinal.IsZero() && p.InRemaining.Eq(netFinal) {
		applyCurveSegmentAtY(ctx, p, netFinal, yFinal)
	}
	if !p.InRemaining.IsZero() {
		applyCurveSegment(steps, ctx, p)
	}
}
