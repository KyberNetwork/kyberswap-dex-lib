package liquidfiprop

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestExpiresAt(t *testing.T) {
	sim := newSim(t, func(e *Extra) { e.ExpiredAtMs = 1_700_000_000_999 }, true)
	require.Equal(t, time.Unix(1_700_000_000, 0), sim.ExpiresAt())
	require.Equal(t, sim.ExpiresAt(), sim.CloneState().(*PoolSimulator).ExpiresAt())

	require.True(t, newSim(t, func(e *Extra) { e.ExpiredAtMs = 1_700_000_000_999 }, false).ExpiresAt().IsZero())
}
