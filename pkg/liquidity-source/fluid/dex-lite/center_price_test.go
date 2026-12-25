package dexLite

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/KyberNetwork/ethrpc"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

func TestPoolTracker_GetCenterPrice(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":` +
			`"0x0000000000000000000000000000000000000000000000000000000000000007"}`))
	}))
	defer srv.Close()

	price, err := NewPoolTracker(&Config{}, ethrpc.New(srv.URL)).getCenterPrice(context.Background(), 1, DexKey{}, nil)

	require.NoError(t, err)
	assert.Equal(t, uint256.NewInt(7), price)
}

// A pool with a center price contract quotes at that price, not at the stored one.
func TestPoolSimulator_ExternalCenterPrice(t *testing.T) {
	t.Parallel()
	sim := *poolSim
	vars := *sim.DexVars
	vars.CenterPriceContractAddress, vars.RebalancingStatus, vars.CenterPriceShiftActive = big256.U1, 1, false
	sim.PoolState.NewCenterPrice = uint256.MustFromDecimal("1200000000000000000000000000")

	price, _, err := sim.getPricesAndReservesWithState(&vars)

	require.NoError(t, err)
	assert.Equal(t, sim.PoolState.NewCenterPrice, price)
}

// A swap stamps the interaction time, so a rebalancing shift restarts from the stored center price.
func TestPoolSimulator_UpdateState_RestartsRebalancing(t *testing.T) {
	t.Parallel()
	sim := poolSim.CloneState().(*PoolSimulator)
	vars := *sim.DexVars
	vars.RebalancingStatus, vars.CenterPriceShiftActive = 2, false
	sim.DexVars = &vars
	// last interaction 100s ago, shifting time 1000s, max center price far above
	cps := uint256.NewInt(sim.BlockTimestamp - 100)
	cps.Or(cps, new(uint256.Int).Lsh(uint256.NewInt(1000), BitPosCenterPriceShiftShiftingTime))
	cps.Or(cps, new(uint256.Int).Lsh(uint256.NewInt(1<<27|100), BitPosCenterPriceShiftMaxCenterPrice))
	sim.PoolState.CenterPriceShift = cps
	stored := expandCenterPrice(vars.CenterPrice)

	shifted, _, err := sim.getPricesAndReservesWithState(sim.DexVars)
	require.NoError(t, err)
	require.True(t, shifted.Gt(stored))

	sim.UpdateState(pool.UpdateStateParams{SwapInfo: SwapInfo{NewDexVars: sim.DexVars}})
	price, _, err := sim.getPricesAndReservesWithState(sim.DexVars)

	require.NoError(t, err)
	assert.Equal(t, stored, price)
}
