package obric

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// big.Int forms of the native methods, so the tests keep their expected values.

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	return testutil.LegacySim{IPoolSim: s}.CalcAmountOut(params)
}

func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	return testutil.LegacySim{IPoolSim: s}.CalcAmountIn(params)
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	testutil.LegacySim{IPoolSim: s}.UpdateBalance(params)
}
