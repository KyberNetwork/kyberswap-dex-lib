package woofiv21

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// big.Int forms of the native methods, so the tests keep their expected values.

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	res, err := testutil.LegacySim{IPoolSim: s}.CalcAmountOut(params)
	if res != nil {
		res.Fee = nil // native results have none
	}
	return res, err
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	testutil.LegacySim{IPoolSim: s}.UpdateBalance(params)
}
