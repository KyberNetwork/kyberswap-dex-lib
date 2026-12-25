package meta

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// big.Int views of the simulator, for tests that hold big.Int values.

func (t *PoolSimulator) CalcAmountOut(params testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	return testutil.CalcAmountOutNative(t, params.TokenAmountIn, params.TokenOut, nil)
}

func (t *PoolSimulator) UpdateBalance(params testutil.UpdateBalanceParams) {
	amt := func(a pool.TokenAmount) pool.TokenAmt {
		return pool.TokenAmt{Token: a.Token, Amount: *uint256.MustFromBig(a.Amount)}
	}
	t.UpdateState(pool.UpdateStateParams{TokenAmountIn: amt(params.TokenAmountIn),
		TokenAmountOut: amt(params.TokenAmountOut), SwapInfo: params.SwapInfo})
}
