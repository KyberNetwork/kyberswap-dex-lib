package testutil

import (
	"errors"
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

var errInvalidAmount = errors.New("amount is not a uint256")

func isUint256(b *big.Int) bool { return b != nil && b.Sign() >= 0 && b.BitLen() <= 256 }

func toAmt(t pool.TokenAmount) pool.TokenAmt {
	return pool.TokenAmt{Token: t.Token, Amount: *uint256.MustFromBig(t.Amount)}
}

// CalcAmountOutNative quotes with CalcAmtOut and returns big.Int amounts. A LegacyPoolSim that is no ICalcAmtOut, as
// an old model kept to compare with, quotes with its CalcAmountOut.
func CalcAmountOutNative(sim any, in pool.TokenAmount, tokenOut string,
	limit pool.SwapLimit) (*CalcAmountOutResult, error) {
	native, ok := sim.(pool.ICalcAmtOut)
	if !ok {
		return sim.(LegacyPoolSim).CalcAmountOut(CalcAmountOutParams{TokenAmountIn: in, TokenOut: tokenOut, Limit: limit})
	}
	if !isUint256(in.Amount) {
		return nil, errInvalidAmount
	}
	res, err := native.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: toAmt(in), TokenOut: tokenOut, Limit: limit})
	if err != nil || res == nil {
		return nil, err
	}
	return &CalcAmountOutResult{
		TokenAmountOut:         bigAmt(res.TokenAmountOut),
		Fee:                    &pool.TokenAmount{Token: res.TokenAmountOut.Token, Amount: new(big.Int)}, // native results have no fee
		RemainingTokenAmountIn: bigAmt(res.RemainingTokenAmountIn),
		Gas:                    res.Gas,
		SwapInfo:               res.SwapInfo,
	}, nil
}

// CalcAmountInNative quotes with CalcAmtIn and returns big.Int amounts.
func CalcAmountInNative(sim any, param CalcAmountInParams) (*CalcAmountInResult, error) {
	if l, ok := sim.(LegacySim); ok {
		sim = l.IPoolSim
	}
	if !isUint256(param.TokenAmountOut.Amount) {
		return nil, errInvalidAmount
	}
	res, err := sim.(pool.ICalcAmtIn).CalcAmtIn(pool.CalcAmtInParams{
		TokenAmountOut: toAmt(param.TokenAmountOut), TokenIn: param.TokenIn, Limit: param.Limit})
	if err != nil || res == nil {
		return nil, err
	}
	return &CalcAmountInResult{
		TokenAmountIn:           bigAmt(res.TokenAmountIn),
		Fee:                     &pool.TokenAmount{Token: res.TokenAmountIn.Token, Amount: new(big.Int)}, // native results have no fee
		RemainingTokenAmountOut: bigAmt(res.RemainingTokenAmountOut),
		Gas:                     res.Gas,
		SwapInfo:                res.SwapInfo,
	}, nil
}

func QuoteOut(sim any, params CalcAmountOutParams) (*CalcAmountOutResult, error) {
	return CalcAmountOutNative(sim, params.TokenAmountIn, params.TokenOut, params.Limit)
}
