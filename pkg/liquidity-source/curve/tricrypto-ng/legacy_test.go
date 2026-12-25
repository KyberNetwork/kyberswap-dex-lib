package tricryptong

import (
	"fmt"

	"github.com/holiman/uint256"
	"github.com/pkg/errors"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Legacy big.Int methods, kept for parity tests until the golden data is removed.

func (t *PoolSimulator) CalcAmountOut(param testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut

	var tokenIndexFrom = t.GetTokenIndex(tokenAmountIn.Token)
	var tokenIndexTo = t.GetTokenIndex(tokenOut)
	if tokenIndexFrom < 0 || tokenIndexTo < 0 {
		return nil, fmt.Errorf("tokenIndexFrom %v or tokenIndexTo %v is not correct",
			tokenIndexFrom, tokenIndexTo)
	}

	var amountOut, fee, amount uint256.Int
	amount.SetFromBig(tokenAmountIn.Amount)
	var swapInfo SwapInfo
	err := t.GetDy(
		tokenIndexFrom,
		tokenIndexTo,
		&amount,
		&amountOut, &fee, &swapInfo.K0, swapInfo.Xp[:],
	)
	if err != nil {
		return nil, err
	} else if amountOut.IsZero() {
		return nil, ErrZero
	}
	A, gamma := t._A_gamma()
	if err = t.tweak_price(A, gamma, swapInfo.Xp, nil, &swapInfo.K0,
		swapInfo.LastPrices[:], swapInfo.PriceScale[:], swapInfo.PriceOracle[:], &swapInfo.PriceOracleTimestamp, &swapInfo.XcpProfit, &swapInfo.D,
		&swapInfo.VirtualPrice); err != nil {
		return nil, errors.WithMessage(err, "tweak price")
	}

	return &testutil.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{
			Token:  tokenOut,
			Amount: amountOut.ToBig(),
		},
		Fee: &pool.TokenAmount{
			Token:  tokenOut,
			Amount: fee.ToBig(),
		},
		Gas:      t.gas,
		SwapInfo: swapInfo,
	}, nil
}

func (t *PoolSimulator) CalcAmountIn(param testutil.CalcAmountInParams) (*testutil.CalcAmountInResult, error) {
	tokenIn := param.TokenIn
	tokenAmountOut := param.TokenAmountOut

	var tokenIndexFrom = t.GetTokenIndex(tokenIn)
	var tokenIndexTo = t.GetTokenIndex(tokenAmountOut.Token)
	if tokenIndexFrom < 0 || tokenIndexTo < 0 {
		return nil, fmt.Errorf("tokenIndexFrom %v or tokenIndexTo %v is not correct",
			tokenIndexFrom, tokenIndexTo)
	}

	var amountIn, feeDy, amountOut uint256.Int
	amountOut.SetFromBig(tokenAmountOut.Amount)

	var swapInfo SwapInfo
	err := t.GetDx(
		tokenIndexFrom,
		tokenIndexTo,
		&amountOut,
		&amountIn,
		&feeDy,
		&swapInfo.K0,
		swapInfo.Xp[:],
	)
	if err != nil {
		return nil, err
	} else if amountIn.IsZero() {
		return nil, ErrZero
	}
	// tweak_price only prevents small swaps. commented out as needed updates were not implemented in GetDx
	// A, gamma := t._A_gamma()
	// if err = t.tweak_price(A, gamma, swapInfo.Xp, nil, &swapInfo.K0,
	// 	swapInfo.LastPrices[:], swapInfo.PriceScale[:], &swapInfo.XcpProfit, &swapInfo.D,
	// 	&swapInfo.VirtualPrice); err != nil {
	// 	return nil, errors.WithMessage(err, "tweak price")
	// }

	return &testutil.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{
			Token:  tokenIn,
			Amount: amountIn.ToBig(),
		},
		Fee: &pool.TokenAmount{
			Token:  tokenAmountOut.Token,
			Amount: feeDy.ToBig(),
		},
		Gas:      t.gas,
		SwapInfo: swapInfo,
	}, nil
}

func (t *PoolSimulator) UpdateBalance(params testutil.UpdateBalanceParams) {
	testutil.LegacySim{IPoolSim: t}.UpdateBalance(params)
}
