package msgpack

import (
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	spireprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/spire-prop"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The router serializes simulators between processes: the restored one must recompile
// its curve and quote exactly like the original, including after a swap updated it.
func TestSpirePropRoundTrip(t *testing.T) {
	raw, err := os.ReadFile("../liquidity-source/spire-prop/testdata/base-fixture.json")
	require.NoError(t, err)
	var fixture []struct{ Pool entity.Pool }
	require.NoError(t, json.Unmarshal(raw, &fixture))
	sim, err := spireprop.NewPoolSimulator(pool.FactoryParams{EntityPool: fixture[0].Pool})
	require.NoError(t, err)
	tokens := sim.GetTokens()
	params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: tokens[1], Amount: *uint256.NewInt(100_000_000)}, TokenOut: tokens[0]}
	first, err := sim.CalcAmtOut(params)
	require.NoError(t, err)
	sim.UpdateState(pool.UpdateStateParams{SwapInfo: first.SwapInfo})

	encoded, err := EncodePoolSimsMap(map[string]pool.IPoolSim{"p": sim})
	require.NoError(t, err)
	decoded, err := DecodePoolSimsMap(encoded)
	require.NoError(t, err)
	want, err := sim.CalcAmtOut(params)
	require.NoError(t, err)
	got, err := decoded["p"].CalcAmtOut(params)
	require.NoError(t, err)
	require.Equal(t, want.TokenAmountOut, got.TokenAmountOut)
	require.Equal(t, sim.CalcLimit(), decoded["p"].CalcLimit())
	require.True(t, want.TokenAmountOut.Amount.Lt(&first.TokenAmountOut.Amount), "the swap before encoding must persist")
}
