package classical

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// big.Int forms of the native methods, so the tests keep their expected values.

func (p *PoolSimulator) CalcAmountOut(params testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	return testutil.LegacySim{IPoolSim: p}.CalcAmountOut(params)
}

func (p *PoolSimulator) CalcAmountIn(params testutil.CalcAmountInParams) (*testutil.CalcAmountInResult, error) {
	return testutil.LegacySim{IPoolSim: p}.CalcAmountIn(params)
}

func (p *PoolSimulator) UpdateBalance(params testutil.UpdateBalanceParams) {
	testutil.LegacySim{IPoolSim: p}.UpdateBalance(params)
}
