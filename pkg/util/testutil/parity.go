package testutil

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func bigAmt(t *pool.TokenAmt) *pool.TokenAmount {
	if t == nil {
		return nil
	}
	return &pool.TokenAmount{Token: t.Token, Amount: t.Amount.ToBig()}
}

// CalcAmountOutNative quotes with the native CalcAmtOut and returns big.Int amounts, or with the legacy
// CalcAmountOut for a pool that has no native method yet. For tests of a pool whose legacy method is gone.
func CalcAmountOutNative(sim any, in pool.TokenAmount, tokenOut string,
	limit pool.SwapLimit) (*pool.CalcAmountOutResult, error) {
	native, ok := sim.(pool.ICalcAmtOut)
	if !ok {
		return sim.(pool.ILegacyCalcAmountOut).CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: in, TokenOut: tokenOut, Limit: pool.AsSwapLimitBig(limit)})
	}
	res, err := native.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: in.Token, Amount: *uint256.MustFromBig(in.Amount)},
		TokenOut:      tokenOut,
		Limit:         limit,
	})
	if err != nil || res == nil {
		return nil, err
	}
	return &pool.CalcAmountOutResult{
		TokenAmountOut:         bigAmt(res.TokenAmountOut),
		Fee:                    &pool.TokenAmount{Token: res.TokenAmountOut.Token, Amount: new(big.Int)}, // native results have no fee
		RemainingTokenAmountIn: bigAmt(res.RemainingTokenAmountIn),
		Gas:                    res.Gas,
		SwapInfo:               res.SwapInfo,
	}, nil
}

// CalcAmountInNative quotes with the native CalcAmtIn and returns big.Int amounts, or with the legacy
// CalcAmountIn for a pool that has no native method. For tests of a pool whose legacy method is gone.
func CalcAmountInNative(sim any, param pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	native, ok := sim.(pool.ICalcAmtIn)
	if !ok {
		return sim.(pool.IPoolExactOutSimulator).CalcAmountIn(param)
	}
	res, err := native.CalcAmtIn(pool.CalcAmtInParams{
		TokenAmountOut: pool.TokenAmt{Token: param.TokenAmountOut.Token, Amount: *uint256.MustFromBig(param.TokenAmountOut.Amount)},
		TokenIn:        param.TokenIn,
	})
	if err != nil || res == nil {
		return nil, err
	}
	return &pool.CalcAmountInResult{
		TokenAmountIn:           bigAmt(res.TokenAmountIn),
		Fee:                     &pool.TokenAmount{Token: res.TokenAmountIn.Token, Amount: new(big.Int)}, // native results have no fee
		RemainingTokenAmountOut: bigAmt(res.RemainingTokenAmountOut),
		Gas:                     res.Gas,
		SwapInfo:                res.SwapInfo,
	}, nil
}

// QuoteOut accepts legacy test fixtures for either simulator API.
func QuoteOut(sim any, params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if old, ok := sim.(pool.ILegacyCalcAmountOut); ok {
		return old.CalcAmountOut(params)
	}
	if params.Limit != nil {
		panic("use CalcAmountOutNative for quotes with a uint256 inventory")
	}
	return CalcAmountOutNative(sim, params.TokenAmountIn, params.TokenOut, nil)
}
