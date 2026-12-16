package spireprop

import (
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func TestExpiresAt(t *testing.T) {
	p := loadFixture(t)[0].Pool
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	blockTs := time.Now().Unix() - 5
	extra.BlockTimestamp = uint64(blockTs)
	raw, err := json.Marshal(&extra)
	require.NoError(t, err)
	p.Extra = string(raw)

	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	require.Equal(t, time.Unix(blockTs, 0).Add(maxStateAge), sim.ExpiresAt())
	require.Equal(t, sim.ExpiresAt(), sim.CloneState().(*PoolSimulator).ExpiresAt())

	sim, err = NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	require.True(t, sim.ExpiresAt().IsZero())
}
