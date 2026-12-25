package iziswap

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The big.Int forms of the quotes, kept for the tests: exact-out keeps the signed remainder.

func (p *PoolSimulator) CalcAmountOut(params testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	res, err := testutil.CalcAmountOutNative(p, params.TokenAmountIn, params.TokenOut, nil)
	if err == nil {
		res.Fee = &pool.TokenAmount{Token: params.TokenAmountIn.Token}
	}
	return res, err
}

func (p *PoolSimulator) CalcAmountIn(params testutil.CalcAmountInParams) (*testutil.CalcAmountInResult, error) {
	tokenOut := params.TokenAmountOut.Token
	desired, overflow := uint256.FromBig(params.TokenAmountOut.Amount)
	if overflow {
		return nil, ErrInvalidAmount
	}
	amountIn, filled, ret, err := p.swapExactOut(params.TokenIn, tokenOut, desired)
	if err != nil {
		return nil, err
	}
	return &testutil.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: params.TokenIn, Amount: amountIn.ToBig()},
		RemainingTokenAmountOut: &pool.TokenAmount{Token: tokenOut,
			Amount: new(big.Int).Sub(params.TokenAmountOut.Amount, filled.ToBig())},
		Fee: &pool.TokenAmount{Token: tokenOut},
		Gas: gasBase + gasPerCrossedLiqPt*ret.CrossedPoints,
		SwapInfo: iZiSwapInfo{
			nextPoint:      ret.CurrentPoint,
			nextLiquidity:  ret.Liquidity,
			nextLiquidityX: ret.LiquidityX,
		},
	}, nil
}
