package lo1inch

import (
	"math/big"

	"github.com/KyberNetwork/blockchain-toolkit/integer"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Test-only adapter: it keeps the big.Int call shapes of the tests and their expected values over the native
// methods.

type amountOutParams struct {
	TokenAmountIn pool.TokenAmount
	TokenOut      string
	Limit         pool.SwapLimit
}

type updateParams struct {
	TokenAmountIn, TokenAmountOut, Fee pool.TokenAmount
	SwapInfo                           any
	SwapLimit                          pool.SwapLimit
}

func toAmt(t pool.TokenAmount) (amt pool.TokenAmt) {
	amt.Token = t.Token
	if t.Amount != nil {
		amt.Amount.SetFromBig(t.Amount)
	}
	return amt
}

func (p *PoolSimulator) CalcAmountOut(params amountOutParams) (*testutil.CalcAmountOutResult, error) {
	res, err := p.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: toAmt(params.TokenAmountIn),
		TokenOut: params.TokenOut, Limit: params.Limit})
	if err != nil {
		return nil, err
	}
	return &testutil.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: res.TokenAmountOut.Token, Amount: res.TokenAmountOut.Amount.ToBig()},
		Fee:            &pool.TokenAmount{Token: params.TokenAmountIn.Token, Amount: integer.Zero()},
		Gas:            res.Gas,
		SwapInfo:       res.SwapInfo,
	}, nil
}

func (p *PoolSimulator) UpdateBalance(params updateParams) {
	p.UpdateState(pool.UpdateStateParams{TokenAmountIn: toAmt(params.TokenAmountIn),
		TokenAmountOut: toAmt(params.TokenAmountOut), SwapInfo: params.SwapInfo, SwapLimit: params.SwapLimit})
}

func (p *PoolSimulator) CalculateLimit() map[string]*big.Int {
	limits := p.CalcLimit()
	if limits == nil {
		return nil
	}
	out := make(map[string]*big.Int, len(limits))
	for k, v := range limits {
		out[k] = v.ToBig()
	}
	return out
}
