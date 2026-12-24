package unibtc

import (
	"math/big"
	"testing"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func TestPoolSimulator_CalcAmountOut_UnknownTokenIn(t *testing.T) {
	t.Parallel()

	var res *pool.CalcAmountOutResult
	var err error
	require.NotPanics(t, func() {
		res, err = testutil.LegacySim{IPoolSim: poolSim}.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: "0x000000000000000000000000000000000000dead", Amount: big.NewInt(100000000000)},
			TokenOut:      entityPool.Tokens[3].Address,
		})
	})
	require.Nil(t, res)
	require.ErrorIs(t, err, ErrUnsupportedSwap)
}
