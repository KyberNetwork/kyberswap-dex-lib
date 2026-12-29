package arberaden

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// AssetSupplies is the pod's balance of the asset: a bond deposits into it.
func TestPoolSimulator_UpdateState_BondAddsAsset(t *testing.T) {
	t.Parallel()
	sim := poolSim.CloneState().(*PoolSimulator)
	amtIn := uint256.NewInt(1e18)
	res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: sim.Info.Tokens[1], Amount: *amtIn},
		TokenOut:      sim.Info.Tokens[0],
	})
	require.NoError(t, err)
	want := new(uint256.Int).Add(sim.AssetSupplies[0], amtIn)

	sim.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: sim.Info.Tokens[1], Amount: *amtIn},
		TokenAmountOut: *res.TokenAmountOut,
		SwapInfo:       res.SwapInfo,
	})

	require.Equal(t, want.Dec(), sim.AssetSupplies[0].Dec())
}
