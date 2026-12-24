package twocryptong

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Legacy big.Int methods for the tests' golden values, which include the fee.

func (t *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	amountOut, fee, swapInfo, err := t.quoteExactIn(param.TokenAmountIn.Token, param.TokenOut,
		uint256.MustFromBig(param.TokenAmountIn.Amount))
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: param.TokenOut, Amount: amountOut.ToBig()},
		Fee:            &pool.TokenAmount{Token: param.TokenOut, Amount: fee.ToBig()},
		Gas:            t.gas,
		SwapInfo:       swapInfo,
	}, nil
}

func (t *PoolSimulator) CalcAmountIn(param pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	amountIn, fee, swapInfo, err := t.quoteExactOut(param.TokenIn, param.TokenAmountOut.Token,
		uint256.MustFromBig(param.TokenAmountOut.Amount))
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: param.TokenIn, Amount: amountIn.ToBig()},
		Fee:           &pool.TokenAmount{Token: param.TokenAmountOut.Token, Amount: fee.ToBig()},
		Gas:           t.gas,
		SwapInfo:      swapInfo,
	}, nil
}

func (t *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	testutil.LegacySim{IPoolSim: t}.UpdateBalance(params)
}
