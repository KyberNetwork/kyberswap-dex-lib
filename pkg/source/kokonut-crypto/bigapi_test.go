package kokonutcrypto

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// big.Int wrappers for the golden tests, which also check the fee.

func (t *PoolSimulator) CalcAmountOut(param testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	dy, fee, err := t.GetDy(t.GetTokenIndex(param.TokenAmountIn.Token), t.GetTokenIndex(param.TokenOut),
		uint256.MustFromBig(param.TokenAmountIn.Amount))
	if err != nil {
		return nil, err
	}
	return &testutil.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: param.TokenOut, Amount: dy.ToBig()},
		Fee:            &pool.TokenAmount{Token: param.TokenOut, Amount: fee.ToBig()},
		Gas:            t.gas.Exchange,
	}, nil
}

func (t *PoolSimulator) Swap(tokenAmountIn pool.TokenAmount, tokenOut string) (*pool.TokenAmount, *pool.TokenAmount,
	int64, error) {
	dy, err := t.Exchange(t.GetTokenIndex(tokenAmountIn.Token), t.GetTokenIndex(tokenOut),
		uint256.MustFromBig(tokenAmountIn.Amount))
	if err != nil {
		return nil, nil, 0, err
	}
	return &pool.TokenAmount{Token: tokenOut, Amount: dy.ToBig()}, nil, t.gas.Exchange, nil
}
