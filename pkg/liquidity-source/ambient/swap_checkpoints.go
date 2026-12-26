package ambient

import (
	"sort"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// SwapCheckpoints quotes amounts of one pool state and direction as CalcAmtOut does. It builds the
// pool's bitmap view once instead of once per amount, and sweeps the curve once with an amount that
// no step can use up, marking where the sweep stands before each round. Each step of a round that
// reaches its tick, and each tick it crosses, goes the same way for any amount that has enough left
// for it, and takes a fixed part of it; so a quote resumes CalcAmtOut's own sweep from the last
// mark whose least such amount it reaches, and its result is CalcAmtOut's, unit for unit.
type SwapCheckpoints struct {
	p                 *PoolSimulator
	tokenIn, tokenOut string

	walked bool
	view   *SnapshotBitmapView
	marks  []swapCheckpoint
}

// maxSwapCheckpoints bounds the walk; a quote past its last mark resumes from there.
const maxSwapCheckpoints = 1 << 12

var _ = pool.RegisterLegacyAmtOutQuoter((*PoolSimulator).newAmtOutQuoter)

func (p *PoolSimulator) newAmtOutQuoter(tokenIn, tokenOut string) pool.IAmtOutQuoter {
	return &SwapCheckpoints{p: p, tokenIn: tokenIn, tokenOut: tokenOut}
}

// CalcAmtOut is p.CalcAmtOut(params).
func (q *SwapCheckpoints) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	p := q.p
	if params.TokenAmountIn.Amount.IsZero() || params.TokenAmountIn.Token != q.tokenIn ||
		params.TokenOut != q.tokenOut {
		return p.CalcAmtOut(params)
	}
	inBaseQty, ok := p.matchDirection(params.TokenAmountIn.Token, params.TokenOut)
	if !ok {
		return p.CalcAmtOut(params)
	}
	var swap SwapDirective
	swap.InBaseQty, swap.IsBuy = inBaseQty, inBaseQty
	swap.Qty = params.TokenAmountIn.Amount
	swap.LimitPrice = defaultLimitPrice(inBaseQty)
	if !q.walked {
		q.walk(inBaseQty)
	}
	k := sort.Search(len(q.marks), func(i int) bool { return q.marks[i].need.Gt(&swap.Qty) }) - 1
	if k < 0 {
		return p.CalcAmtOut(params)
	}
	m := &q.marks[k]
	curve, accum := m.curve, m.accum
	swap.Qty.Sub(&swap.Qty, &m.consumed)
	q.view.boundaryExceeded = m.boundaryExceeded
	acc, err := sweepFrom(&curve, &accum, &swap, &p.state.PoolParams, q.view, m.midTick, nil)
	if err != nil {
		return nil, err
	}
	res, err := p.sweepResult(inBaseQty, &curve, &swap, acc, q.view)
	if err != nil {
		return nil, err
	}
	return p.amtOutResult(params, res)
}

// walk sweeps the direction with an amount no step can use up, marking the sweep before each round.
func (q *SwapCheckpoints) walk(inBaseQty bool) {
	p := q.p
	q.walked = true
	levels := p.levels
	if levels == nil {
		levels = buildLevels(p.state)
	}
	q.view = newSnapshotBitmapView(p.state, levels)
	rec := &sweepRecorder{ok: true, view: q.view}
	rec.start.SetAllOne()
	defer func() {
		_ = recover() // a panic ends the walk; quotes past its marks take CalcAmountOut's path
		q.marks = rec.marks
		q.view.boundaryExceeded = false
	}()

	curve := p.state.Curve
	swap := SwapDirective{Qty: rec.start, InBaseQty: inBaseQty, IsBuy: inBaseQty,
		LimitPrice: defaultLimitPrice(inBaseQty)}
	if swap.IsBuy && curve.PriceRoot.Cmp(&swap.LimitPrice) >= 0 ||
		!swap.IsBuy && curve.PriceRoot.Cmp(&swap.LimitPrice) <= 0 {
		return // SweepSwap does nothing
	}
	_, _ = sweepFrom(&curve, NewSwapAccum(), &swap, &p.state.PoolParams, q.view,
		GetTickAtSqrtRatio(curve.PriceRoot), rec)
}

// swapCheckpoint is where the walk's sweep stands before a round.
type swapCheckpoint struct {
	// need is the least amount whose sweep goes as the walk's up to here; consumed is what it took.
	need, consumed   uint256.Int
	curve            CurveState
	accum            SwapAccum
	midTick          int32
	boundaryExceeded bool
}

// sweepRecorder follows the walk's sweep: what each step needs of the amount to go as it did, and
// where the sweep stands before each round.
type sweepRecorder struct {
	start uint256.Int // the walk's amount
	need  uint256.Int
	ok    bool // false once a step went in a way that depends on the amount
	view  *SnapshotBitmapView
	marks []swapCheckpoint
}

// atLeast raises need to the amount the sweep has taken so far, plus rel.
func (r *sweepRecorder) atLeast(swap *SwapDirective, rel *uint256.Int) {
	var abs uint256.Int
	abs.Sub(&r.start, &swap.Qty)
	if _, overflow := abs.AddOverflow(&abs, rel); overflow {
		r.ok = false
		return
	}
	if abs.Gt(&r.need) {
		r.need.Set(&abs)
	}
}

func (r *sweepRecorder) mark(curve *CurveState, accum *SwapAccum, swap *SwapDirective, midTick int32) bool {
	if !r.ok || len(r.marks) == maxSwapCheckpoints {
		return false
	}
	m := swapCheckpoint{need: r.need, curve: *curve, accum: *accum, midTick: midTick,
		boundaryExceeded: r.view.boundaryExceeded}
	m.consumed.Sub(&r.start, &swap.Qty)
	r.marks = append(r.marks, m)
	return true
}

// toLimit records what swapToLimit's step to limitPrice needs: bookExchFees books the fees of the
// whole flow to limitPrice when swap.Qty is at least it, and (afterFees) swapOverCurve rolls the price
// to limitPrice when swap.Qty is above it.
func (r *sweepRecorder) toLimit(curve *CurveState, swap *SwapDirective, limitPrice uint256.Int, afterFees bool) {
	if !r.ok {
		return
	}
	u := calcLimitFlowsUncapped(curve, swap.InBaseQty, limitPrice)
	if afterFees {
		if !u.Lt(&swap.Qty) {
			r.ok = false
			return
		}
		u.AddUint64(&u, 1) // below swap.Qty, so no overflow
	} else if u.Gt(&swap.Qty) {
		r.ok = false
		return
	}
	r.atLeast(swap, &u)
}

// spent records that the step that rolled the price left swap.Qty, which setCurvePos does only when
// the amount is above what it spent.
func (r *sweepRecorder) spent(_ *uint256.Int, swap *SwapDirective) {
	if !r.ok {
		return
	}
	if swap.Qty.IsZero() {
		r.ok = false
		return
	}
	r.atLeast(swap, uint256.NewInt(1))
}

// shave records what crossing the bump tick needs: ShaveAtBump burns burnDown of what is left, and
// fails unless more than that is left.
func (r *sweepRecorder) shave(curve *CurveState, swap *SwapDirective) {
	if !r.ok {
		return
	}
	var liq, burnDown uint256.Int
	ActiveLiquidity(&liq, curve)
	PriceToTokenPrecision(&burnDown, &liq, &curve.PriceRoot, swap.InBaseQty)
	if _, overflow := burnDown.AddOverflow(&burnDown, uint256.NewInt(1)); overflow {
		r.ok = false
		return
	}
	r.atLeast(swap, &burnDown)
}
