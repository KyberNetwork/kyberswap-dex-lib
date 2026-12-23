package uniswapv4

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"

	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// AmtOutQuoter quotes amounts of one pool state as CalcAmtOut does, with the v3 swap of the pool's own
// state quoted by the v3 amount-out quoter, which runs the swap loop once per direction. Taxes and hooks run
// per amount as in CalcAmtOut; a swap at a fee a hook or the protocol fee set is quoted by
// CalcAmtOut's own v3 call.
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

func (q *AmtOutQuoter) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return q.p.calcAmtOutTaxed(param, q.calcAmtOut)
}

func (q *AmtOutQuoter) calcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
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

// CalcAmtOutValue is the value of CalcAmtOut(param) (pool.IAmtOutValueQuoter). A plain swap (no token tax, no hook
// that swaps, both tokens the pool's own and not its Few wrapper, no native rescale, the direction's swap fee the
// pool's) is the v3 swap's value checked as CalcAmtOut checks it; anything else is CalcAmtOut's value.
func (q *AmtOutQuoter) CalcAmtOutValue(param pool.CalcAmtOutParams) (pool.AmtOutValue, error) {
	p := q.p
	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	in, out := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenOut)
	if in < 0 || out < 0 || p.chainID == valueobject.ChainIDArc || p.hookSwaps() ||
		p.fewWrapperIdx >= 0 && in == p.fewWrapperIdx ||
		p.taxHandler.HasSellTax(tokenIn) || p.taxHandler.HasBuyTax(tokenOut) {
		return q.valueOf(param)
	}
	zeroForOne := in == 0
	if fee, err := p.swapFee(zeroForOne, nil); err != nil {
		return pool.AmtOutValue{}, err
	} else if fee != p.V3Pool.Fee {
		return q.valueOf(param)
	}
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
	if err := CheckInt128(&param.TokenAmountIn.Amount, &v.AmountOut); err != nil {
		return pool.AmtOutValue{}, err
	}
	return v, nil
}

// valueOf is CalcAmtOut's value.
func (q *AmtOutQuoter) valueOf(param pool.CalcAmtOutParams) (pool.AmtOutValue, error) {
	res, err := q.CalcAmtOut(param)
	if err != nil {
		return pool.AmtOutValue{}, err
	}
	return pool.AmtOutValueOf(res), nil
}
