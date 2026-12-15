package few_v1

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// TestFewTokensBijection guards that every (ChainID, FewTokenAddress) and
// (ChainID, UnwrapTokenAddress) is unique and lowercase within this generation,
// which uniswapv4.PoolSimulator.CanSwapTo relies on for its cached miss fast path.
func TestFewTokensBijection(t *testing.T) {
	t.Parallel()
	type chainAddr struct {
		chain valueobject.ChainID
		addr  string
	}
	seenFew := make(map[chainAddr]string, len(fewTokens))
	seenUnwrap := make(map[chainAddr]string, len(fewTokens))
	for _, tok := range fewTokens {
		require.Equal(t, strings.ToLower(tok.FewTokenAddress), tok.FewTokenAddress, "FewTokenAddress must be lowercase")
		require.Equal(t, strings.ToLower(tok.UnwrapTokenAddress), tok.UnwrapTokenAddress, "UnwrapTokenAddress must be lowercase")

		fk := chainAddr{tok.ChainID, tok.FewTokenAddress}
		require.NotContains(t, seenFew, fk, "duplicate FewTokenAddress %s on chain %d", tok.FewTokenAddress, tok.ChainID)
		seenFew[fk] = tok.UnwrapTokenAddress

		uk := chainAddr{tok.ChainID, tok.UnwrapTokenAddress}
		require.NotContains(t, seenUnwrap, uk, "duplicate UnwrapTokenAddress %s on chain %d", tok.UnwrapTokenAddress, tok.ChainID)
		seenUnwrap[uk] = tok.FewTokenAddress
	}
}
