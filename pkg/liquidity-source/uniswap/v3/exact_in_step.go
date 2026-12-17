package uniswapv3

import (
	"github.com/holiman/uint256"
)

// swapState is the exact-input swap loop's state between two steps.
type swapState struct {
	remaining, calculated, price, liquidity uint256.Int
	tick                                    int
	crossInitTickLoops, crossEmptyWordLoops int
	paidWords                               int // empty words walked exactly at nonzero liquidity, toward floatWalkAfterWords
	// The next tick in the list stays the same while the loop walks empty words toward it.
	listTick, listPos      int
	listInit, haveListTick bool
}

// exactInLoop is what stays the same over the steps of exact-input swaps of one pool direction at the default price
// limit. Its step is one iteration of Pool.swap's loop, exact input only; ExactInQuoter's tests pin the two to the
// same results, bit for bit.
type exactInLoop struct {
	p          *Pool
	zeroForOne bool
	limit      uint256.Int
	upEdges    *upEdgeTable

	limitTick      int // the tick at limit, once haveLimitTick
	haveLimitTick  bool
	run            floatRun   // the last float run of empty words walked
	runWordsPriced int        // words priced into run, for tests
	target         stepTarget // the input the last step needed to reach its target
}

func newExactInLoop(p *Pool, zeroForOne bool) exactInLoop {
	l := exactInLoop{p: p, zeroForOne: zeroForOne}
	if zeroForOne {
		l.limit = *MinSqrtRatioU256P1
	} else {
		l.limit = *MaxSqrtRatioU256M1
	}
	return l
}

// start is the loop's state before its first step: the pool's, with nothing taken.
func (l *exactInLoop) start() swapState {
	return swapState{price: l.p.SqrtRatioX96, liquidity: l.p.Liquidity, tick: l.p.TickCurrent}
}

func (l *exactInLoop) done(st *swapState) bool {
	return st.remaining.IsZero() || l.limit.Eq(&st.price)
}

// result is the swap's result in GetOutputAmountV2's form: the output positive.
func (st *swapState) result() SwapResult {
	r := SwapResult{
		SqrtRatioX96:        st.price,
		Liquidity:           st.liquidity,
		RemainingAmountIn:   st.remaining,
		CurrentTick:         st.tick,
		CrossInitTickLoops:  st.crossInitTickLoops,
		CrossEmptyWordLoops: st.crossEmptyWordLoops,
	}
	r.AmountCalculated.Neg(&st.calculated)
	return r
}

// step runs one iteration of the loop. fixed reports that the step changed the state the same way it would for any
// larger remaining amount: it reached its target (which costs what the target costs, whatever is left beyond that),
// and a run of empty words priced in float after it walked all of its words.
func (l *exactInLoop) step(st *swapState) (fixed bool, err error) {
	p, zeroForOne := l.p, l.zeroForOne
	sqrtPriceStartX96 := st.price
	var sqrtPriceNextX96 uint256.Int

	if !st.haveListTick {
		if st.listTick, st.listPos, st.listInit, err = nextInitializedTickPos(p.Ticks, st.tick,
			zeroForOne); err != nil {
			return false, err
		}
	}
	tickNext, slicePos, initialized := clampToWord(st.tick, p.TickSpacing, zeroForOne, st.listTick, st.listPos,
		st.listInit)
	st.haveListTick = slicePos == noSlicePos

	if tickNext < MinTick {
		tickNext = MinTick
		sqrtPriceNextX96 = *MinSqrtRatioU256
	} else if tickNext > MaxTick {
		tickNext = MaxTick
		sqrtPriceNextX96 = *MaxSqrtRatioU256P1
	} else if slicePos == noSlicePos && zeroForOne {
		sqrtPriceNextX96 = downEdgeSqrtPrice(tickNext)
	} else if slicePos == noSlicePos {
		if l.upEdges == nil {
			l.upEdges = upEdgeTableFor(p.TickSpacing)
		}
		if l.upEdges != nil {
			sqrtPriceNextX96 = l.upEdges.sqrtPrice(tickNext, p.TickSpacing)
		} else if err = GetSqrtRatioAtTick(tickNext, &sqrtPriceNextX96); err != nil {
			return false, err
		}
	} else {
		sqrtPriceNextX96 = p.TickSqrtPrices[slicePos]
	}

	var targetValue uint256.Int
	if zeroForOne && l.limit.Gt(&sqrtPriceNextX96) || !zeroForOne && l.limit.Lt(&sqrtPriceNextX96) {
		targetValue = l.limit
	} else {
		targetValue = sqrtPriceNextX96
	}

	var nxtSqrtPriceX96, amountInPlusFee, amountOut uint256.Int
	if st.liquidity.IsZero() {
		nxtSqrtPriceX96 = targetValue
	} else if err = l.computeStep(&st.price, &targetValue, &st.liquidity, &st.remaining, p.Fee,
		&nxtSqrtPriceX96, &amountInPlusFee, &amountOut); err != nil {
		return false, err
	}
	fixed = nxtSqrtPriceX96.Eq(&targetValue)

	fullyCrossed := st.price.Set(&nxtSqrtPriceX96).Eq(&sqrtPriceNextX96)

	st.remaining.Sub(&st.remaining, &amountInPlusFee)
	st.calculated.Sub(&st.calculated, &amountOut)
	// A step that lands on its target only by rounding the price can take more than was left. The remaining amount
	// then reads as negative (the quoter's inputs stay below 2^255) and the next step runs ComputeSwapStep's
	// exact-output path, which a larger input does not run: such a step is not fixed.
	fixed = fixed && st.remaining.Sign() >= 0

	if fullyCrossed {
		if initialized {
			t, err := getTick(p.Ticks, tickNext)
			if err != nil {
				return false, err
			} else if zeroForOne {
				st.liquidity.Sub(&st.liquidity, (*uint256.Int)(t.LiquidityNet))
			} else {
				st.liquidity.Add(&st.liquidity, (*uint256.Int)(t.LiquidityNet))
			}
			if st.liquidity.Sign() < 0 {
				return false, errOverflowUint128
			}
			st.crossInitTickLoops++
		} else {
			st.crossEmptyWordLoops++
			if !st.liquidity.IsZero() {
				st.paidWords++
			}
		}
		if zeroForOne {
			st.tick = tickNext - 1
		} else {
			st.tick = tickNext
		}
		if slicePos == noSlicePos && (st.liquidity.IsZero() || st.paidWords >= floatWalkAfterWords) {
			var words int
			var all bool
			if st.tick, words, all, err = l.walkRun(st.tick, st.listTick, &st.liquidity, &st.price, &st.remaining,
				&st.calculated); err != nil {
				return false, err
			}
			st.crossEmptyWordLoops += words
			fixed = fixed && all
		}
	} else if !st.price.Eq(&sqrtPriceStartX96) {
		if st.tick, err = GetTickAtSqrtRatio(&st.price); err != nil {
			return false, err
		}
	}
	return fixed, nil
}
