package metricpropamm

import (
	"os"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func TestExpiresAt(t *testing.T) {
	file, err := os.ReadFile("./pool_state_test.json")
	require.NoError(t, err)
	var state PairData
	require.NoError(t, json.Unmarshal(file, &state))
	extra, reserves, err := convertPoolState(state, &Config{MaxAge: 60, IsV2: true})
	require.NoError(t, err)
	extraBytes, err := json.Marshal(extra)
	require.NoError(t, err)
	const ts = int64(1_700_000_000)
	ep := entity.Pool{
		Address: "0xa07938ea73e9d8eb23535816d073c2731ea24946", Exchange: DexType, Type: DexType, Timestamp: ts,
		Tokens:   []*entity.PoolToken{{Address: testWETH, Decimals: 18}, {Address: testUSDC, Decimals: 6}},
		Reserves: entity.PoolReserves{reserves[0], reserves[1]},
		Extra:    string(extraBytes), StaticExtra: "{}",
	}

	sim, err := NewPoolSimulatorFromParams(pool.FactoryParams{EntityPool: ep, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	require.Equal(t, time.Unix(ts+60, 0), sim.ExpiresAt())
	require.Equal(t, sim.ExpiresAt(), sim.CloneState().(*PoolSimulator).ExpiresAt())

	sim, err = NewPoolSimulatorFromParams(pool.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	require.True(t, sim.ExpiresAt().IsZero())
}
