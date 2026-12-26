package cl

import (
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// AmtOutQuoter quotes amounts of one pool state as CalcAmtOut does, with the v3 swap of the pool's own state quoted by
// the v3 amount-out quoter, which runs the swap loop once per direction. Native rescaling and hooks run per amount as
// in CalcAmtOut; a swap at a fee the hook set is quoted by CalcAmtOut's own v3 call.
type AmtOutQuoter struct {
	p *PoolSimulator
	// in, out and q are the v3 amount-out quoter of the last direction the v3 swap was quoted in.
	in, out string
	q       pool.IAmtOutQuoter
}

var _ = pool.RegisterAmtOutQuoter(func(p *PoolSimulator, _, _ string) pool.IAmtOutQuoter {
	if p.PoolSimulator == nil {
		return nil
	}
	return &AmtOutQuoter{p: p}
})

// CalcAmtOut is p.CalcAmtOut(param).
func (q *AmtOutQuoter) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return q.p.calcAmtOutWith(param, q.inner)
}

func (q *AmtOutQuoter) inner(sim *uniswapv3.PoolSimulator, param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult,
	error) {
	if sim != q.p.PoolSimulator {
		return sim.CalcAmtOut(param)
	}
	if q.q == nil || q.in != param.TokenAmountIn.Token || q.out != param.TokenOut {
		q.in, q.out = param.TokenAmountIn.Token, param.TokenOut
		q.q = pool.NewAmtOutQuoter(sim, q.in, q.out)
	}
	if q.q == nil {
		return sim.CalcAmtOut(param)
	}
	return q.q.CalcAmtOut(param)
}

// CalcAmtOutValue is the value of CalcAmtOut(param) (pool.IAmtOutValueQuoter). A swap of a positive amount with no
// hook or the base hook (no deltas, fee or gas of its own) and no native rescale is the v3 swap's value checked as
// CalcAmtOut checks it; anything else is CalcAmtOut's value.
func (q *AmtOutQuoter) CalcAmtOutValue(param pool.CalcAmtOutParams) (pool.AmtOutValue, error) {
	p := q.p
	if _, base := p.hook.(*BaseHook); p.hook != nil && !base || p.chainID == valueobject.ChainIDArc ||
		param.TokenAmountIn.Amount.IsZero() {
		res, err := q.CalcAmtOut(param)
		if err != nil {
			return pool.AmtOutValue{}, err
		}
		return pool.AmtOutValueOf(res), nil
	}
	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	if q.q == nil || q.in != tokenIn || q.out != tokenOut {
		q.in, q.out = tokenIn, tokenOut
		q.q = pool.NewAmtOutQuoter(p.PoolSimulator, q.in, q.out)
	}
	var v pool.AmtOutValue
	var err error
	if q.q == nil {
		res, err := p.PoolSimulator.CalcAmtOut(param)
		if err != nil {
			return pool.AmtOutValue{}, err
		}
		v = pool.AmtOutValueOf(res)
	} else if v, err = pool.CalcAmtOutValue(q.q, pool.CalcAmtOutParams{TokenAmountIn: param.TokenAmountIn,
		TokenOut: tokenOut}); err != nil {
		return pool.AmtOutValue{}, err
	}
	if err := uniswapv4.CheckInt128(&param.TokenAmountIn.Amount, &v.AmountOut); err != nil {
		return pool.AmtOutValue{}, err
	}
	return v, nil
}
