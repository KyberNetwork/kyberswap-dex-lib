package mantisswap

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// big.Int form of the native quote, so the tests keep their expected values.
func (p *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	return testutil.LegacySim{IPoolSim: p}.CalcAmountOut(params)
}
