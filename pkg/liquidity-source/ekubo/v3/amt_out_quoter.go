package ekubov3

import (
	"strings"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/pools"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/quoting"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// AmtOutQuoter quotes amounts of one direction of a concentrated pool's state, without an extension or with MEV
// capture, as CalcAmountOut does (pools.AmtOutQuoter).
type AmtOutQuoter struct {
	p        *PoolSimulator
	q        pools.AmtOutQuoter
	isToken1 bool
}

var _ = pool.RegisterLegacyAmtOutQuoter((*PoolSimulator).newAmtOutQuoter)

func (p *PoolSimulator) newAmtOutQuoter(tokenIn, _ string) pool.IAmtOutQuoter {
	isToken1 := strings.EqualFold(tokenIn, p.GetTokens()[1])
	var q pools.AmtOutQuoter
	switch ep := p.EkuboPool.(type) {
	case *pools.ConcentratedPool:
		q = pools.NewConcentratedSwapCheckpoints(ep, isToken1)
	case *pools.MevCapturePool:
		q = pools.NewMevCaptureAmtOutQuoter(ep, isToken1)
	default:
		return nil
	}
	return &AmtOutQuoter{p: p, q: q, isToken1: isToken1}
}

// CalcAmtOut is the pool's IPoolSim adapter's CalcAmtOut.
func (q *AmtOutQuoter) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return pool.CalcAmtOutWithLegacy(param, func(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
		return q.p.calcAmountOut(param, q.quote)
	})
}

func (q *AmtOutQuoter) quote(amount *uint256.Int, isToken1 bool) (*quoting.Quote, error) {
	if isToken1 != q.isToken1 {
		return q.p.Quote(amount, isToken1) // the other direction
	}
	return q.q.Quote(amount)
}
