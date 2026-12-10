package refprice_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/refprice"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The route finder receives simulators msgpack-encoded: a decoded one must quote the same.
// pkg/msgpack imports every hook, hence the external test package.
func TestMsgpackRoundTrip(t *testing.T) {
	sim, params := refprice.SampledSimulator(t)
	encoded, err := msgpack.EncodePoolSimulatorsMap(map[string]pool.IPoolSimulator{"p": sim})
	require.NoError(t, err)
	decoded, err := msgpack.DecodePoolSimulatorsMap(encoded)
	require.NoError(t, err)

	want, err := sim.CalcAmountOut(params)
	require.NoError(t, err)
	got, err := decoded["p"].CalcAmountOut(params)
	require.NoError(t, err)
	assert.Equal(t, want.TokenAmountOut.Amount.String(), got.TokenAmountOut.Amount.String())
	assert.Equal(t, sim.GetExchange(), decoded["p"].GetExchange())
}
