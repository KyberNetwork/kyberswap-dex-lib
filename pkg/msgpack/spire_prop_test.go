package msgpack

import (
	"math/big"
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	spireprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/spire-prop"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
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
	params := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: tokens[1], Amount: big.NewInt(100_000_000)}, TokenOut: tokens[0]}
	first, err := sim.CalcAmountOut(params)
	require.NoError(t, err)
	sim.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: first.SwapInfo})

	encoded, err := EncodePoolSimulatorsMap(map[string]pool.IPoolSimulator{"p": sim})
	require.NoError(t, err)
	decoded, err := DecodePoolSimulatorsMap(encoded)
	require.NoError(t, err)
	want, err := sim.CalcAmountOut(params)
	require.NoError(t, err)
	got, err := testutil.QuoteOut(decoded["p"], params)
	require.NoError(t, err)
	require.Equal(t, want.TokenAmountOut, got.TokenAmountOut)
	require.Equal(t, sim.CalculateLimit(), decoded["p"].CalculateLimit())
	require.Equal(t, -1, want.TokenAmountOut.Amount.Cmp(first.TokenAmountOut.Amount), "the swap before encoding must persist")
}
