package nightlyprop

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestExpiresAt(t *testing.T) {
	// The price is valid through 1_700_000_000_500 + 30_000 ms. The walk refuses it from the
	// quote second 1_700_000_031 on, so the expiry is 1_700_000_030.
	extra := simExtra(t, 1_700_000_000_500)
	sim := newSim(t, extra, true)
	require.Equal(t, time.Unix(1_700_000_030, 0), sim.ExpiresAt())
	require.Equal(t, sim.ExpiresAt(), sim.CloneState().(*PoolSimulator).ExpiresAt())

	require.True(t, newSim(t, extra, false).ExpiresAt().IsZero())

	extra.PriceAvailable = false
	require.True(t, newSim(t, extra, true).ExpiresAt().IsZero())
}
