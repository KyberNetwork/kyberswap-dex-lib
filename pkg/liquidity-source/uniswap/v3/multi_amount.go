package uniswapv3

import (
	"errors"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// ErrInputsNotAscending is ExactInQuoter.Quote's error for an input below the one before.
var ErrInputsNotAscending = errors.New("exact-in quoter inputs must not decrease")

// ExactInQuoter quotes exact-input swaps of one pool direction at the default price limit, for inputs that never
// decrease, in one walk of the pool.
//
// A step of the swap loop that reaches its target takes the amounts its start, target and liquidity give, whatever
// input is left beyond what it takes; a run of empty words priced in float that walks all of its words does the
// same. So the swap of an input repeats, step by step, the swap of any smaller input up to that one's last such step.
// The quoter keeps the state after the last such step of the inputs quoted so far and resumes each new input from
// there with the same loop, so each quote is GetOutputAmountV2's, bit for bit (amounts, price, liquidity, tick and
// the loop counts gas is priced from), for about one step per input instead of the whole walk.
//
// The pool must not change while the quoter is in use. A quoter is not safe for concurrent use.
type ExactInQuoter struct {
	loop    exactInLoop
	front   swapState   // the state after the last step every larger input takes alike
	spent   uint256.Int // the input front took, fee included
	prev    uint256.Int // the last input quoted
	started bool
	steps   int // loop steps run, for tests
}

// NewExactInQuoter returns a quoter of p's zeroForOne direction (token0 in).
func (p *Pool) NewExactInQuoter(zeroForOne bool) *ExactInQuoter {
	q := &ExactInQuoter{loop: newExactInLoop(p, zeroForOne)}
	q.front = q.loop.start()
	return q
}

// Quote returns p.GetOutputAmountV2(zeroForOne, amountIn, 0). amountIn must be at least the input of the last call
// not refused with ErrInputsNotAscending; otherwise Quote refuses it with that error.
func (q *ExactInQuoter) Quote(amountIn uint256.Int) (SwapResult, error) {
	if q.started && amountIn.Lt(&q.prev) {
		return SwapResult{}, ErrInputsNotAscending
	}
	q.started, q.prev = true, amountIn
	if len(q.loop.p.Ticks) == 0 || amountIn.Sign() < 0 { // GetOutputAmountV2 reads the latter as an exact output
		return q.loop.p.GetOutputAmountV2(q.loop.zeroForOne, amountIn, uint256.Int{})
	}
	st := q.front
	st.remaining.Sub(&amountIn, &q.spent)
	extend := true
	for !q.loop.done(&st) {
		q.steps++
		fixed, err := q.loop.step(&st)
		if err != nil {
			return SwapResult{}, err
		}
		if extend = extend && fixed; extend {
			q.front = st
			q.spent.Sub(&amountIn, &st.remaining)
		}
	}
	return st.result(), nil
}

var _ pool.IMultiAmtOutSimulator = (*PoolSimulator)(nil)

// CalcAmtOuts is CalcAmtOut at each of amountsIn (see pool.IMultiAmtOutSimulator), with one ExactInQuoter walk for
// all of them.
func (p *PoolSimulator) CalcAmtOuts(param pool.CalcAmtOutParams, amountsIn []uint256.Int) ([]pool.AmtOutQuote,
	error) {
	if err := pool.ValidateAmountsIn(amountsIn); err != nil {
		return nil, err
	}
	quotes := make([]pool.AmtOutQuote, len(amountsIn))
	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 || p.isBuyRestricted(tokenOut) {
		for i := range amountsIn { // the same error for every amount
			param.TokenAmountIn.Amount = amountsIn[i]
			quotes[i].Result, quotes[i].Err = p.CalcAmtOut(param)
		}
		return quotes, nil
	}
	q := p.V3Pool.NewExactInQuoter(tokenInIndex == 0)
	backings := make([]calcAmtOutBacking, len(amountsIn)) // one allocation for all the results
	for i := range amountsIn {
		if p.exceedsMaxTxU256(tokenIn, &amountsIn[i]) {
			quotes[i].Err = ErrMaxTxExceeded
		} else if result, err := q.Quote(amountsIn[i]); err != nil {
			quotes[i].Err = err
		} else if err = p.checkAmtOut(tokenOut, tokenOutIndex, &result); err != nil {
			quotes[i].Err = err
		} else {
			quotes[i].Result = p.amtOutResult(tokenIn, tokenOut, &result, &backings[i])
		}
	}
	return quotes, nil
}

// MultiAmtOutSimulator returns p: CalcAmtOuts matches p's CalcAmtOut (see pool.IMultiAmtOutSimulator).
func (p *PoolSimulator) MultiAmtOutSimulator() pool.IPoolSim { return p }
