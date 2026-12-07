package uniswapv4

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type expiringHook struct {
	*BaseHook
	at time.Time
}

func (h *expiringHook) ExpiresAt() time.Time { return h.at }

func TestPoolSimulatorExpiresAtFromHook(t *testing.T) {
	at := time.Unix(1_700_000_060, 0)
	var sim pool.IPoolSimulator = &PoolSimulator{hook: &expiringHook{BaseHook: &BaseHook{}, at: at}}
	require.Equal(t, at, sim.(pool.IPoolSimulatorWithExpiry).ExpiresAt())
	require.True(t, pool.IsExpired(sim, at.Add(time.Second)))
	require.False(t, pool.IsExpired(sim, at))

	// A plain pool, or one whose hook has no age bound, never expires.
	require.True(t, (&PoolSimulator{}).ExpiresAt().IsZero())
	require.True(t, (&PoolSimulator{hook: &BaseHook{}}).ExpiresAt().IsZero())
}
