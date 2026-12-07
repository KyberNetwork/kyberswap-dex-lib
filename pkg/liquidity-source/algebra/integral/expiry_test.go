package integral

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/algebra/integral/nami"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func TestExpiresAt(t *testing.T) {
	const now = uint32(1793779223)
	old := blockTimestamp
	blockTimestamp = func() uint32 { return now }
	t.Cleanup(func() { blockTimestamp = old })

	snapshot := uint64(now) - 10
	candidate := namiSnapshotPool(t, snapshot)
	sim, err := newPoolSimulatorWithParams(pool.FactoryParams{EntityPool: candidate, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	require.Equal(t, time.Unix(int64(snapshot+nami.MaxSnapshotAge), 0), sim.ExpiresAt())
	require.Equal(t, sim.ExpiresAt(), sim.CloneState().(*PoolSimulator).ExpiresAt())

	sim, err = newPoolSimulatorWithParams(pool.FactoryParams{EntityPool: candidate})
	require.NoError(t, err)
	require.True(t, sim.ExpiresAt().IsZero())

	// Other Algebra venues have no nami snapshot and never expire.
	sim, err = newPoolSimulatorWithParams(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	require.True(t, sim.ExpiresAt().IsZero())
}
