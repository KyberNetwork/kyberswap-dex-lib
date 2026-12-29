package dexv2

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Legacy big.Int CalcAmountOut, kept for parity tests until the golden data is removed.
// The amount math was already uint256; only the amount-in, limit and result boundary was big.Int.

func (p *PoolSimulator) CalcAmountOut(param testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	if err := p.checkSupported(); err != nil {
		return nil, err
	}
	var amountIn uint256.Int
	if amt := param.TokenAmountIn.Amount; amt == nil || amt.Sign() < 0 || amountIn.SetFromBig(amt) {
		return nil, ErrAmountOutOfLimits
	}
	var get limitGetter
	if limit := param.Limit; limit != nil {
		get = limit.GetLimit
	}
	res, err := p.calcAmtOut(param.TokenAmountIn.Token, param.TokenOut, &amountIn, get)
	if err != nil {
		return nil, err
	}
	return &testutil.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: res.TokenAmountOut.Token, Amount: res.TokenAmountOut.Amount.ToBig()},
		Fee:            &pool.TokenAmount{Token: param.TokenAmountIn.Token},
		Gas:            res.Gas,
		SwapInfo:       res.SwapInfo,
	}, nil
}

func (p *PoolSimulator) CalculateLimit() map[string]*big.Int {
	limits := p.CalcLimit()
	if limits == nil {
		return nil
	}
	result := make(map[string]*big.Int, len(limits))
	for key, value := range limits {
		result[key] = value.ToBig()
	}
	return result
}

func (p *PoolSimulator) UpdateBalance(params testutil.UpdateBalanceParams) {
	p.update(params.SwapInfo, params.TokenAmountIn.Token, params.TokenAmountOut.Token, updateLimit(params.SwapLimit))
}
