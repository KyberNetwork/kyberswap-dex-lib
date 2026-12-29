package swapbasedperp

import (
	"testing"

	"github.com/holiman/uint256"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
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
				_, err := sim.CalcAmtOut(pool.CalcAmtOutParams{
					TokenAmountIn: pool.TokenAmt{Token: token, Amount: *uint256.NewInt(1e18)}, TokenOut: out})
				require.ErrorIs(t, err, ErrVaultSwapsNotEnabled)
			}
		}
	}
}

func TestCloneFeeVault(t *testing.T) {
	v := new(Vault)
	orig := &PoolSimulator{vault: v, vaultUtils: NewVaultUtils(v)}
	cloned := orig.CloneState().(*PoolSimulator)
	require.NotSame(t, v, cloned.vault)
	require.Same(t, cloned.vault, cloned.vaultUtils.vault)
	require.Same(t, v, orig.vaultUtils.vault)
}
