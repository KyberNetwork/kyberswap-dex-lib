package thogprop

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// calcAmountOut lets the big.Int based tests quote at a fixed time.
func (s *PoolSimulator) calcAmountOut(params pool.CalcAmountOutParams, nowMs int64) (*pool.CalcAmountOutResult, error) {
	amount, overflow := uint256.FromBig(params.TokenAmountIn.Amount)
	if overflow {
		return nil, ErrOverflow
	}
	res, err := s.calcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: params.TokenAmountIn.Token, Amount: *amount},
		TokenOut:      params.TokenOut,
	}, nowMs)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: params.TokenOut, Amount: res.TokenAmountOut.Amount.ToBig()},
		Gas:            res.Gas,
		SwapInfo:       res.SwapInfo,
	}, nil
}
