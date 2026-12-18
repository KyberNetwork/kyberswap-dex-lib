package uniswapv4

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"

	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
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
