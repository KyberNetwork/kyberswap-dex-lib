package unipoolv3_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	unipoolv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The router receives simulators through pkg/msgpack: every fixture state, with its transient storage and route
// time, decodes to the same simulator and encodes again to the same bytes.
func TestMsgpackRoundTrip(t *testing.T) {
	t.Parallel()
	sims := unipoolv3.FixtureSimulators(t)
	for i, sim := range sims {
		enc, err := msgpack.EncodePoolSimulatorsMap(map[string]pool.IPoolSimulator{"p": sim})
		require.NoError(t, err)
		dec, err := msgpack.DecodePoolSimulatorsMap(enc)
		require.NoError(t, err)
		got, ok := dec["p"].(*unipoolv3.PoolSimulator)
		require.True(t, ok)
		assert.True(t, sim.SameState(got), "state %d", i)
		assert.Equal(t, sim.GetReserves(), got.GetReserves(), "state %d", i)
		again, err := msgpack.EncodePoolSimulatorsMap(map[string]pool.IPoolSimulator{"p": got})
		require.NoError(t, err)
		assert.Equal(t, enc, again, "state %d", i)
	}
	t.Logf("%d states", len(sims))
}
