package bancorv3

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// big.Int forms of the native methods, so the tests keep their expected values.

func (s *PoolSimulator) CalcAmountOut(params testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	return testutil.LegacySim{IPoolSim: s}.CalcAmountOut(params)
}

func (s *PoolSimulator) CalcAmountIn(params testutil.CalcAmountInParams) (*testutil.CalcAmountInResult, error) {
	return testutil.LegacySim{IPoolSim: s}.CalcAmountIn(params)
}
