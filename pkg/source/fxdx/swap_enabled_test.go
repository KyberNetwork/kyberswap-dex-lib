package fxdx

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// A vault with swaps disabled fails every swap with ErrVaultSwapsNotEnabled, so it lists no tokens to swap; with swaps
// enabled, the same vault lists every other whitelisted token.
func TestCanSwapToIsEmptyWhileSwapsAreDisabled(t *testing.T) {
	tokens := []string{"0xa", "0xb", "0xc"}
	for _, enabled := range []bool{false, true} {
		sim := PoolSimulator{vault: &Vault{WhitelistedTokens: tokens, IsSwapEnabled: enabled}}
		sim.Info.Tokens = tokens
		for _, token := range tokens {
			var others []string
			for _, other := range tokens {
				if other != token {
					others = append(others, other)
				}
			}
			if enabled {
				require.ElementsMatch(t, others, sim.CanSwapTo(token))
				require.ElementsMatch(t, others, sim.CanSwapFrom(token))
				continue
			}
			require.Empty(t, sim.CanSwapTo(token))
			require.Empty(t, sim.CanSwapFrom(token))
			for _, out := range others {
				_, err := testutil.LegacySim{IPoolSim: &sim}.CalcAmountOut(testutil.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: token, Amount: big.NewInt(1e18)}, TokenOut: out})
				require.ErrorIs(t, err, ErrVaultSwapsNotEnabled)
			}
		}
	}
}
