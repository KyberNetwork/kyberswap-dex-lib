package dsp

import (
	"math/big"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// big.Int forms of the native methods, so the tests keep their expected values.

func (p *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	return testutil.LegacySim{IPoolSim: p}.CalcAmountOut(params)
}

func (p *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	testutil.LegacySim{IPoolSim: p}.UpdateBalance(params)
}

func bigReserves(p *PoolSimulator) []*big.Int {
	return testutil.LegacySim{IPoolSim: p}.GetReserves()
}
