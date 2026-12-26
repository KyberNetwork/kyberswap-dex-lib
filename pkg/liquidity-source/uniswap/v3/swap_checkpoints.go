package uniswapv3

import (
	"sort"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"

	"github.com/holiman/uint256"
)

// swapCursor is the swap loop's state between two iterations: everything the next iteration reads.
type swapCursor struct {
	sqrtPriceX96        uint256.Int
	tick                int
	liquidity           uint256.Int
	used                uint256.Int // input spent so far, fees included
	amountCalculated    uint256.Int // as swap keeps it: minus the output so far
	crossInitTickLoops  int
	crossEmptyWordLoops int
	paidWords           int
	listTick, listPos   int
	listInit            bool
	haveListTick        bool
}

// swapCheckpoint is the cursor after a loop iteration of a swap that had input to spare, and the least
// input for which a swap from the pool's state passes through it with the same cursor.
type swapCheckpoint struct {
	cur      swapCursor
	safeFrom uint256.Int
}

// SwapCheckpoints quotes exact-input swaps of one direction on one pool state. It runs the swap loop once,
// with input to spare, and keeps the loop's state after each iteration; a quote resumes the loop at
// the last state its input passes through, instead of walking every tick before it again. A quote's
// result is the one Pool.Swap gives, unit for unit.
//
// The state after an iteration that crossed to its target does not depend on the input, once the input pays for the
// crossing and some is left before it (the loop stops when none is): ComputeSwapStep reaches its target when the input
// left, less fee, covers the step's input. An iteration that also priced a run of empty words in float (walkWordsFloat)
// walks as far for an input only when the input covers each word with room, so its mark is used only for an input of at
// least twice the run's spend, after the fee, past the mark before it; a smaller input resumes from the mark before,
// and the loop walks the run as Swap does.
//
// The pool must not change while the checkpoints are used. They are not safe for concurrent use.
type SwapCheckpoints struct {
	p          *Pool
	zeroForOne bool
	limit      uint256.Int
	limitGiven bool // checked against the price as Swap checks a limit it is given
	upEdges    *upEdgeTable
	runs       wordRuns // the float runs walked, for the quotes that walk them again
	marks      []swapCheckpoint
	live       swapCursor // the cursor after the last mark, with the spare input
	ended      bool       // the loop ended: the price limit, or no tick left
	err        error
}

// checkpointSpare is the input the checkpoints' loop runs with: more than any token supply, small enough
// that a sum of steps stays below 2^255.
var checkpointSpare = new(uint256.Int).Lsh(uint256.NewInt(1), 200)

// NewSwapCheckpoints makes exact-input checkpoints for zeroForOne swaps on p's current state, to the price limit
// sqrtPriceLimitX96 (zero: the end of the price range, as Swap).
func (p *Pool) NewSwapCheckpoints(zeroForOne bool, sqrtPriceLimitX96 uint256.Int) *SwapCheckpoints {
	l := &SwapCheckpoints{p: p, zeroForOne: zeroForOne, limitGiven: !sqrtPriceLimitX96.IsZero(), runs: wordRuns{}}
	if sqrtPriceLimitX96.IsZero() {
		if zeroForOne {
			sqrtPriceLimitX96 = *MinSqrtRatioU256P1
		} else {
			sqrtPriceLimitX96 = *MaxSqrtRatioU256M1
		}
	}
	l.limit = sqrtPriceLimitX96
	l.live = swapCursor{sqrtPriceX96: p.SqrtRatioX96, tick: p.TickCurrent, liquidity: p.Liquidity}
	l.marks = []swapCheckpoint{{cur: l.live}}
	if len(p.Ticks) == 0 {
		l.ended = true
	}
	return l
}

// Swap is p.Swap(zeroForOne, amountIn, limit). The checkpoints are for exact inputs: a negative amountIn, 2^255 or
// more, is an exact output to Pool.Swap, which runs it.
func (l *SwapCheckpoints) Swap(amountIn uint256.Int) (SwapResult, error) {
	if amountIn.Sign() < 0 {
		var limit uint256.Int
		if l.limitGiven {
			limit = l.limit
		}
		return l.p.Swap(l.zeroForOne, amountIn, limit)
	}
	if !l.limitGiven {
	} else if l.zeroForOne {
		if l.limit.Lt(MinSqrtRatioU256) {
			return SwapResult{}, ErrSqrtPriceLimitX96TooLow
		} else if !l.limit.Lt(&l.p.SqrtRatioX96) {
			return SwapResult{}, ErrSqrtPriceLimitX96TooHigh
		}
	} else if l.limit.Gt(MaxSqrtRatioU256) {
		return SwapResult{}, ErrSqrtPriceLimitX96TooHigh
	} else if !l.limit.Gt(&l.p.SqrtRatioX96) {
		return SwapResult{}, ErrSqrtPriceLimitX96TooLow
	}
	if len(l.p.Ticks) == 0 {
		return SwapResult{RemainingAmountIn: amountIn, SqrtRatioX96: l.p.SqrtRatioX96, Liquidity: l.p.Liquidity,
			CurrentTick: l.p.TickCurrent}, nil
	}
	for !l.ended && l.err == nil && !amountIn.Lt(&l.marks[len(l.marks)-1].safeFrom) {
		l.extend()
	}
	k := sort.Search(len(l.marks), func(i int) bool { return amountIn.Lt(&l.marks[i].safeFrom) }) - 1
	cur := l.marks[k].cur
	var remaining uint256.Int
	remaining.Sub(&amountIn, &cur.used)
	if err := l.p.resume(l.zeroForOne, true, &l.limit, &cur, &remaining, &l.upEdges, l.runs); err != nil {
		return SwapResult{}, err
	}
	return SwapResult{
		AmountCalculated:    cur.amountCalculated,
		SqrtRatioX96:        cur.sqrtPriceX96,
		Liquidity:           cur.liquidity,
		RemainingAmountIn:   remaining,
		CurrentTick:         cur.tick,
		CrossInitTickLoops:  cur.crossInitTickLoops,
		CrossEmptyWordLoops: cur.crossEmptyWordLoops,
	}, nil
}

// GetOutputAmountV2 is Pool.GetOutputAmountV2 for the checkpoints' direction and limit.
func (l *SwapCheckpoints) GetOutputAmountV2(inputAmount uint256.Int) (SwapResult, error) {
	sr, err := l.Swap(inputAmount)
	if err != nil {
		return SwapResult{}, err
	}
	sr.AmountCalculated.Neg(&sr.AmountCalculated)
	return sr, nil
}

// extend runs one more iteration of the loop with the spare input and keeps the state after it.
func (l *SwapCheckpoints) extend() {
	prev := l.live
	var remaining uint256.Int
	remaining.Sub(checkpointSpare, &prev.used)
	if remaining.IsZero() || l.limit.Eq(&prev.sqrtPriceX96) {
		l.ended = true
		return
	}
	cur := prev
	// no runs: the spare input walks each run to its end, and quotes keep only the words they reach
	walked, err := l.p.iterate(l.zeroForOne, true, &l.limit, &cur, &remaining, &l.upEdges, nil)
	if err != nil {
		l.err, l.ended = err, true
		return
	}
	cur.used.Sub(checkpointSpare, &remaining)
	m := swapCheckpoint{cur: cur, safeFrom: cur.used}
	if walked {
		// twice the run's spend over the fee's share, and a unit to spare, past the mark before
		var spend, slack uint256.Int
		spend.Sub(&cur.used, &prev.used)
		slack.Mul(&spend, uint256.NewInt(2*maxFeeInt))
		slack.Div(&slack, uint256.NewInt(maxFeeInt-uint64(l.p.Fee)))
		slack.AddUint64(&slack, 2*maxFeeInt/(maxFeeInt-uint64(l.p.Fee))+2)
		m.safeFrom.Add(&prev.used, &slack)
		if m.safeFrom.Lt(&cur.used) {
			m.safeFrom = cur.used
		}
	}
	if !prev.used.Lt(&m.safeFrom) {
		// the loop runs an iteration only with input left: an input that ends at the mark before stops there,
		// short of the steps that cost nothing after it (zero liquidity)
		m.safeFrom.AddUint64(&prev.used, 1)
	}
	if last := &l.marks[len(l.marks)-1].safeFrom; m.safeFrom.Lt(last) {
		m.safeFrom = *last // marks stay ordered: a later mark is never safe below an earlier one
	}
	l.live = cur
	l.marks = append(l.marks, m)
	l.ended = l.limit.Eq(&cur.sqrtPriceX96) // with the spare input, every iteration reaches its target
}

// resume runs the swap loop from cur with remaining until it ends, as swap does.
func (p *Pool) resume(zeroForOne, exactInput bool, limit *uint256.Int, cur *swapCursor, remaining *uint256.Int,
	upEdges **upEdgeTable, runs wordRuns) error {
	for !remaining.IsZero() && !limit.Eq(&cur.sqrtPriceX96) {
		if _, err := p.iterate(zeroForOne, exactInput, limit, cur, remaining, upEdges, runs); err != nil {
			return err
		}
	}
	return nil
}

// iterate is one iteration of swap's loop on cur, word for word; walked reports that it priced a run
// of empty words in float.
func (p *Pool) iterate(zeroForOne, exactInput bool, sqrtPriceLimitX96 *uint256.Int, cur *swapCursor,
	amountSpecifiedRemaining *uint256.Int, upEdges **upEdgeTable, runs wordRuns) (walked bool, err error) {
	sqrtPriceX96, tick, liquidity := &cur.sqrtPriceX96, cur.tick, &cur.liquidity
	sqrtPriceStartX96 := *sqrtPriceX96
	var sqrtPriceNextX96 uint256.Int

	if !cur.haveListTick {
		if cur.listTick, cur.listPos, cur.listInit, err = nextInitializedTickPos(p.Ticks, tick,
			zeroForOne); err != nil {
			return false, err
		}
	}
	tickNext, slicePos, initialized := clampToWord(tick, p.TickSpacing, zeroForOne, cur.listTick, cur.listPos,
		cur.listInit)
	cur.haveListTick = slicePos == noSlicePos

	if tickNext < MinTick {
		tickNext = MinTick
		sqrtPriceNextX96 = *MinSqrtRatioU256
	} else if tickNext > MaxTick {
		tickNext = MaxTick
		sqrtPriceNextX96 = *MaxSqrtRatioU256P1
	} else if slicePos == noSlicePos && zeroForOne {
		sqrtPriceNextX96 = downEdgeSqrtPrice(tickNext)
	} else if slicePos == noSlicePos {
		if *upEdges == nil {
			*upEdges = upEdgeTableFor(p.TickSpacing)
		}
		if *upEdges != nil {
			sqrtPriceNextX96 = (*upEdges).sqrtPrice(tickNext, p.TickSpacing)
		} else if err = GetSqrtRatioAtTick(tickNext, &sqrtPriceNextX96); err != nil {
			return false, err
		}
	} else {
		sqrtPriceNextX96 = p.TickSqrtPrices[slicePos]
	}

	var targetValue uint256.Int
	if zeroForOne && sqrtPriceLimitX96.Gt(&sqrtPriceNextX96) ||
		!zeroForOne && sqrtPriceLimitX96.Lt(&sqrtPriceNextX96) {
		targetValue = *sqrtPriceLimitX96
	} else {
		targetValue = sqrtPriceNextX96
	}

	var nxtSqrtPriceX96, amountIn, amountOut, feeAmount uint256.Int
	if liquidity.IsZero() {
		nxtSqrtPriceX96 = targetValue
	} else if err = ComputeSwapStep(sqrtPriceX96, &targetValue, liquidity, amountSpecifiedRemaining,
		p.Fee, &nxtSqrtPriceX96, &amountIn, &amountOut, &feeAmount); err != nil {
		return false, err
	}

	fullyCrossed := sqrtPriceX96.Set(&nxtSqrtPriceX96).Eq(&sqrtPriceNextX96)

	amountInPlusFee := feeAmount.Add(&amountIn, &feeAmount)
	if exactInput {
		amountSpecifiedRemaining.Sub(amountSpecifiedRemaining, amountInPlusFee)
		cur.amountCalculated.Sub(&cur.amountCalculated, &amountOut)
	} else {
		amountSpecifiedRemaining.Add(amountSpecifiedRemaining, &amountOut)
		cur.amountCalculated.Add(&cur.amountCalculated, amountInPlusFee)
	}

	if fullyCrossed {
		if initialized {
			t, err := getTick(p.Ticks, tickNext)
			if err != nil {
				return false, err
			} else if zeroForOne {
				liquidity.Sub(liquidity, (*uint256.Int)(t.LiquidityNet))
			} else {
				liquidity.Add(liquidity, (*uint256.Int)(t.LiquidityNet))
			}
			if liquidity.Sign() < 0 {
				return false, errOverflowUint128
			}
			cur.crossInitTickLoops++
		} else {
			cur.crossEmptyWordLoops++
			if !liquidity.IsZero() {
				cur.paidWords++
			}
		}
		if zeroForOne {
			tick = tickNext - 1
		} else {
			tick = tickNext
		}
		if slicePos == noSlicePos && (liquidity.IsZero() || cur.paidWords >= floatWalkAfterWords) {
			var words int
			if tick, words, err = p.walkWordsFloat(zeroForOne, exactInput, tick, cur.listTick, liquidity,
				sqrtPriceLimitX96, sqrtPriceX96, amountSpecifiedRemaining, &cur.amountCalculated, runs); err != nil {
				return false, err
			}
			cur.crossEmptyWordLoops += words
			walked = words > 0 && !liquidity.IsZero()
		}
	} else if !sqrtPriceX96.Eq(&sqrtPriceStartX96) {
		if tick, err = GetTickAtSqrtRatio(sqrtPriceX96); err != nil {
			return false, err
		}
	}
	cur.tick = tick
	return walked, nil
}

// AmtOutQuoter is CalcAmtOut for one direction of one pool state, quoted on an SwapCheckpoints: the same results
// and errors, unit for unit, without walking every tick again for each amount. The simulator must not change
// while the quoter is used; a quoter is not safe for concurrent use.
type AmtOutQuoter struct {
	p           *PoolSimulator
	checkpoints *SwapCheckpoints
}

var _ = pool.RegisterAmtOutQuoter((*PoolSimulator).newAmtOutQuoter)

// newAmtOutQuoter is an AmtOutQuoter of tokenIn to tokenOut on p's current state, or nil when either is not
// one of p's tokens.
func (p *PoolSimulator) newAmtOutQuoter(tokenIn, tokenOut string) pool.IAmtOutQuoter {
	in, out := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenOut)
	if in < 0 || out < 0 || in == out {
		return nil
	}
	return &AmtOutQuoter{p: p, checkpoints: p.V3Pool.NewSwapCheckpoints(in == 0, uint256.Int{})}
}

// CalcAmtOut is p.CalcAmtOut(params) for the quoter's direction.
func (q *AmtOutQuoter) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if (q.p.GetTokenIndex(params.TokenAmountIn.Token) == 0) != q.checkpoints.zeroForOne {
		return q.p.CalcAmtOut(params) // the other direction
	}
	return q.p.calcAmtOut(params, uint256.Int{}, q.checkpoints.GetOutputAmountV2)
}

// CalcAmtOutValue is the value of CalcAmtOut(params) (pool.IAmtOutValueQuoter), with no result built.
func (q *AmtOutQuoter) CalcAmtOutValue(params pool.CalcAmtOutParams) (pool.AmtOutValue, error) {
	if (q.p.GetTokenIndex(params.TokenAmountIn.Token) == 0) != q.checkpoints.zeroForOne {
		res, err := q.p.CalcAmtOut(params) // the other direction
		if err != nil {
			return pool.AmtOutValue{}, err
		}
		return pool.AmtOutValueOf(res), nil
	}
	return q.p.calcAmtOutValue(params, uint256.Int{}, q.checkpoints.GetOutputAmountV2)
}
