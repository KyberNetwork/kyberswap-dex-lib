package ekubov3

import (
	"strings"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/pools"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/quoting"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// OutQuoter quotes amounts of one direction of a concentrated pool's state, without an extension or with MEV
// capture, as CalcAmountOut does (pools.OutQuoter).
type OutQuoter struct {
	p *PoolSimulator
	q pools.OutQuoter
}

var _ = pool.RegisterLegacyOutQuoter((*PoolSimulator).newOutQuoter)

func (p *PoolSimulator) newOutQuoter(tokenIn, _ string) pool.IOutQuoter {
	isToken1 := strings.EqualFold(tokenIn, p.GetTokens()[1])
	var q pools.OutQuoter
	switch ep := p.EkuboPool.(type) {
	case *pools.ConcentratedPool:
		q = pools.NewConcentratedOutQuoter(ep, isToken1)
	case *pools.MevCapturePool:
		q = pools.NewMevCaptureOutQuoter(ep, isToken1)
	default:
		return nil
	}
	return &OutQuoter{p: p, q: q}
}

// CalcAmtOut is the pool's IPoolSim adapter's CalcAmtOut.
func (q *OutQuoter) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return pool.CalcAmtOutWithLegacy(param, func(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
		return q.p.calcAmountOut(param, q.quote)
	})
}

func (q *OutQuoter) quote(amount *uint256.Int, _ bool) (*quoting.Quote, error) {
	return q.q.Quote(amount)
}
