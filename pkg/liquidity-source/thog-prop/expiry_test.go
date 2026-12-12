package thogprop

import (
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func TestExpiresAt(t *testing.T) {
	const capturedAtMs = int64(1_700_000_000_000)
	build := func(t *testing.T, maxAgeBlocks uint64, staleCheck bool) *PoolSimulator {
		s := stateFrom(t, fixture(t, "deployed-model3.json.gz").Snapshots[0])
		s.BlockNumber = s.small(controlBlock)
		setField(&s, controlMaxAge, u(maxAgeBlocks))
		ep := entityFrom(t, s)
		extra, err := json.Marshal(&Extra{State: s, CapturedAtMs: capturedAtMs})
		require.NoError(t, err)
		ep.Extra = string(extra)
		sim, err := NewPoolSimulatorFromParams(pool.FactoryParams{EntityPool: ep,
			Opts: pool.FactoryOpts{StaleCheck: staleCheck}})
		require.NoError(t, err)
		return sim
	}
	// quoteContext accepts every time through the expiry second and refuses the next second.
	requireBoundary := func(t *testing.T, sim *PoolSimulator) {
		at := sim.ExpiresAt().Unix()
		_, _, err := sim.quoteContext(at * 1000)
		require.NoError(t, err)
		_, _, err = sim.quoteContext((at + 1) * 1000)
		require.ErrorIs(t, err, ErrStaleSnapshot)
	}

	t.Run("on-chain cutoff first", func(t *testing.T) {
		// k = posted + 15 - posted - 1 = 14 blocks of 300 ms: refused after 4,200 ms.
		sim := build(t, 15, true)
		require.Equal(t, time.Unix(1_700_000_004, 0), sim.ExpiresAt())
		_, _, err := sim.quoteContext(capturedAtMs + 4200)
		require.NoError(t, err)
		_, _, err = sim.quoteContext(capturedAtMs + 4201)
		require.ErrorIs(t, err, ErrStaleSnapshot)
		requireBoundary(t, sim)
		require.Equal(t, sim.ExpiresAt(), sim.CloneState().(*PoolSimulator).ExpiresAt())
	})
	t.Run("age backstop first", func(t *testing.T) {
		// The cutoff is 254 blocks away, after the 15,000 ms backstop.
		sim := build(t, 255, true)
		require.Equal(t, time.UnixMilli(capturedAtMs+defaultMaxSnapshotAgeMs), sim.ExpiresAt())
		requireBoundary(t, sim)
	})
	t.Run("no stale check", func(t *testing.T) {
		require.True(t, build(t, 15, false).ExpiresAt().IsZero())
	})
}
