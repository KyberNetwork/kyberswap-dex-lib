package mantisswap

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

// Exchange is the dex ID and Type the dex type; a second dex ID makes them differ.
func TestNewPoolSimulator_ExchangeAndType(t *testing.T) {
	t.Parallel()
	sim, err := NewPoolSimulator(entity.Pool{Exchange: "mantis-fork", Type: DexTypeMantisSwap, Extra: "{}"})
	require.NoError(t, err)
	assert.Equal(t, "mantis-fork", sim.GetExchange())
	assert.Equal(t, DexTypeMantisSwap, sim.GetType())
}
