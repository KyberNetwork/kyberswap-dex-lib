package thogprop_test

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	thogprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/thog-prop"
	wire "github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func TestThogPropPoolSimulatorsMapRoundTrip(t *testing.T) {
	epFresh := thogprop.OutputBoundEntityForTest(t, 350)
	simFresh, err := thogprop.NewPoolSimulatorFromParams(pool.FactoryParams{
		EntityPool: epFresh,
		Opts:       pool.FactoryOpts{StaleCheck: false},
	})
	require.NoError(t, err)

	tokens := simFresh.GetTokens()
	params := testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokens[0], Amount: new(big.Int).Mul(big.NewInt(1_000), big.NewInt(1e6))},
		TokenOut:      tokens[3],
	}
	firstOut, err := testutil.LegacySim{IPoolSim: simFresh}.CalcAmountOut(params)
	require.NoError(t, err)

	simUpdated := simFresh.CloneState().(*thogprop.PoolSimulator)
	simUpdated.UpdateState(pool.UpdateStateParams{SwapInfo: firstOut.SwapInfo})

	encoded, err := wire.EncodePoolSimsMap(map[string]pool.IPoolSim{
		"fresh":   simFresh,
		"updated": simUpdated,
	})
	require.NoError(t, err)

	decoded, err := wire.DecodePoolSimsMap(encoded)
	require.NoError(t, err)
	require.Len(t, decoded, 2)

	for name, orig := range map[string]*thogprop.PoolSimulator{
		"fresh":   simFresh,
		"updated": simUpdated,
	} {
		gotSim, ok := decoded[name].(*thogprop.PoolSimulator)
		require.True(t, ok)
		want, err := testutil.LegacySim{IPoolSim: orig}.CalcAmountOut(params)
		require.NoError(t, err)
		got, err := testutil.LegacySim{IPoolSim: gotSim}.CalcAmountOut(params)
		require.NoError(t, err)
		require.Equal(t, want.TokenAmountOut, got.TokenAmountOut)
		require.Equal(t, orig.GetReserves(), gotSim.GetReserves())
	}
}
