package erc4626

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPoolsListUpdater_StopsAfterWalk pins the one-time listing: once the in-memory offset covers
// every configured vault, later runs must return no pools, with no RPC.
func TestPoolsListUpdater_StopsAfterWalk(t *testing.T) {
	t.Parallel()

	for _, offset := range []int{2, 3} {
		u := NewPoolsListUpdater(&Config{
			DexId:  DexType,
			Vaults: map[string]VaultCfg{"0x1": {}, "0x2": {}},
		}, nil)
		u.offset = offset

		pools, _, err := u.GetNewPools(t.Context(), nil)
		require.NoError(t, err)
		require.Empty(t, pools)
		require.Equal(t, offset, u.offset)
	}
}
