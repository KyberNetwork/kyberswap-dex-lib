package erc4626

import (
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func TestExpiresAt(t *testing.T) {
	var extra map[string]any
	require.NoError(t, json.Unmarshal([]byte(entityPool.Extra), &extra))
	extra["mA"] = 30
	extraBytes, err := json.Marshal(extra)
	require.NoError(t, err)
	ep := entityPool
	ep.Extra = string(extraBytes)

	sim, err := NewPoolSimulatorFromParams(pool.FactoryParams{EntityPool: ep, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	require.Equal(t, time.Unix(ep.Timestamp+30, 0), sim.ExpiresAt())
	require.Equal(t, sim.ExpiresAt(), sim.CloneState().(*PoolSimulator).ExpiresAt())

	sim, err = NewPoolSimulatorFromParams(pool.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	require.True(t, sim.ExpiresAt().IsZero())

	// A vault without MaxAge has no stale check, so it never expires.
	sim, err = NewPoolSimulatorFromParams(pool.FactoryParams{EntityPool: entityPool, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	require.True(t, sim.ExpiresAt().IsZero())
}
