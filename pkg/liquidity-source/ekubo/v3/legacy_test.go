package ekubov3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The big.Int forms of the quotes, kept for the tests.

func (p *PoolSimulator) CalcAmountOut(params testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	return testutil.CalcAmountOutNative(p, params.TokenAmountIn, params.TokenOut, nil)
}

func (p *PoolSimulator) CalcAmountIn(params testutil.CalcAmountInParams) (*testutil.CalcAmountInResult, error) {
	return testutil.CalcAmountInNative(p, params)
}

func (p *PoolSimulator) UpdateBalance(params testutil.UpdateBalanceParams) {
	p.UpdateState(pool.UpdateStateParams{
		TokenAmountIn: pool.TokenAmt{Token: params.TokenAmountIn.Token,
			Amount: *uint256.MustFromBig(params.TokenAmountIn.Amount)},
		SwapInfo: params.SwapInfo,
	})
}
