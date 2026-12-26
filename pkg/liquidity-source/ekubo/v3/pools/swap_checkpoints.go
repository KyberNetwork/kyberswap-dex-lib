package pools

import (
	"sort"

	"github.com/holiman/uint256"

	ekubomath "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/quoting"
)

// AmtOutQuoter quotes exact-input amounts of one direction of a pool's state as the pool's Quote does. It may
// keep work between quotes that depends only on the state, so the pool must not change while it is used. It
// is not safe for concurrent use.
type AmtOutQuoter interface {
	Quote(amount *uint256.Int) (*quoting.Quote, error)
}

// NewConcentratedSwapCheckpoints is an amount-out quoter of p (a ConcentratedPool itself, not a pool that embeds one).
//
// A swap takes every step of its loop before the one it ends in whole (up to the next initialized tick),
// whatever its amount, so the quoter walks the steps once with more than the pool takes, keeping where the
// swap stands after each, and a quote goes on from the last of these that its amount reaches.
func NewConcentratedSwapCheckpoints(p *ConcentratedPool, isToken1 bool) AmtOutQuoter {
	return &concentratedSwapCheckpoints{p: p, isToken1: isToken1}
}

// NewMevCaptureAmtOutQuoter is an amount-out quoter of p.
func NewMevCaptureAmtOutQuoter(p *MevCapturePool, isToken1 bool) AmtOutQuoter {
	return &mevCaptureAmtOutQuoter{p: p, q: concentratedSwapCheckpoints{p: p.ConcentratedPool, isToken1: isToken1}}
}

type mevCaptureAmtOutQuoter struct {
	p *MevCapturePool
	q concentratedSwapCheckpoints
}

func (q *mevCaptureAmtOutQuoter) Quote(amount *uint256.Int) (*quoting.Quote, error) {
	quote, err := q.q.Quote(amount)
	if err != nil {
		return nil, err
	}
	return q.p.mevCaptureQuote(amount, quote)
}

type concentratedSwapCheckpoints struct {
	p        *ConcentratedPool
	isToken1 bool
	walked   bool
	// marks[k] is the swap after its loop's (k+1)-th step with walkIn: used taken in, and the steps before
	// taken whole by any amount of at least reach.
	marks []swapCheckpoint
}

type swapCheckpoint struct {
	sw          concentratedSwap
	used, reach uint256.Int
}

// walkIn is more than any pool takes (an exact input below 2^255): a walk swaps it to take every step whole.
var walkIn = new(uint256.Int).Lsh(uint256.NewInt(1), 200)

// maxStepSlack is how far past a step's own amount the walk looks for the least amount that takes it whole.
const maxStepSlack = 16

func (q *concentratedSwapCheckpoints) Quote(amount *uint256.Int) (*quoting.Quote, error) {
	if amount.Sign() <= 0 || amount.Gt(walkIn) {
		return q.p.Quote(amount, q.isToken1)
	}
	if !q.walked {
		q.walk()
		q.walked = true
	}
	// The last mark the amount reaches.
	k := sort.Search(len(q.marks), func(i int) bool { return amount.Lt(&q.marks[i].reach) }) - 1
	var sw concentratedSwap
	if k < 0 {
		sw = q.p.startSwap(amount, q.isToken1)
	} else {
		m := &q.marks[k]
		sw = m.sw
		sw.amount = amount
		sw.amountRemaining.Sub(amount, &m.used)
		sw.sqrtRatio = m.sw.sqrtRatio.Clone()
	}
	for !sw.done() {
		if err := q.p.swapStep(&sw); err != nil {
			return nil, err
		}
	}
	return q.p.swapQuote(&sw), nil
}

// walk swaps walkIn, keeping a mark after each step that it takes whole and that a smaller amount takes
// the same way; it ends at the first that is not.
func (q *concentratedSwapCheckpoints) walk() {
	p := q.p
	sw := p.startSwap(new(uint256.Int).Set(walkIn), q.isToken1)
	var reach, usedBefore, least uint256.Int
	for !sw.done() {
		nextInitTick, stepSqrtRatioLimit := p.nextStep(&sw)
		step, err := ekubomath.ComputeStep(sw.sqrtRatio, &sw.liquidity, stepSqrtRatioLimit, &sw.amountRemaining,
			sw.isToken1, p.key.Config.Fee)
		if err != nil || !leastWhole(&sw, stepSqrtRatioLimit, step, p.key.Config.Fee, &least) {
			return
		}
		if err = p.applyStep(&sw, &nextInitTick, step); err != nil || sw.amountRemaining.IsZero() {
			return
		}
		var m swapCheckpoint
		m.sw = sw
		m.used.Sub(walkIn, &sw.amountRemaining)
		if least.Add(&least, &usedBefore); least.Gt(&reach) {
			reach.Set(&least)
		}
		m.reach.Set(&reach)
		q.marks = append(q.marks, m)
		usedBefore.Set(&m.used)
	}
}

// leastWhole sets least to the least amount left that takes the swap's next step as step, if it finds one.
// A step that ends exactly at its limit consumes all that is left, so an amount can take it as step (by
// consuming what step does) and the next amount not; the least amount is one whose next amount takes it as
// step too, as every amount above then does (the price a step moves to only grows with the amount).
func leastWhole(sw *concentratedSwap, stepSqrtRatioLimit *uint256.Int, step *ekubomath.SwapResult, fee uint64,
	least *uint256.Int) bool {
	takes := func(amount *uint256.Int) bool {
		res, err := ekubomath.ComputeStep(sw.sqrtRatio, &sw.liquidity, stepSqrtRatioLimit, amount, sw.isToken1, fee)
		return err == nil && res.ConsumedAmount.Eq(step.ConsumedAmount) &&
			res.CalculatedAmount.Eq(step.CalculatedAmount) && res.FeeAmount.Eq(step.FeeAmount) &&
			res.SqrtRatioNext.Eq(step.SqrtRatioNext)
	}
	var try, next uint256.Int
	prev := false
	for d := uint64(0); d <= maxStepSlack+1; d++ {
		if try.AddUint64(step.ConsumedAmount, d); try.IsZero() {
			continue
		}
		ok := takes(&try)
		if ok && prev {
			least.Set(&next)
			return true
		}
		prev = ok
		next.Set(&try)
	}
	return false
}
