package valueobject

import (
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

// The two helpers must rebase the same gas cost to the same amount.
func TestWrapNativeAmtMatchesWrapNativeAmount(t *testing.T) {
	for _, chainID := range []ChainID{ChainIDEthereum, ChainIDArc} {
		for _, amount := range []int64{0, 1, 1e12 - 1, 1e12, 123456789012345678} {
			want := WrapNativeAmount(chainID, big.NewInt(amount))
			got := WrapNativeAmt(chainID, uint256.NewInt(uint64(amount)))
			require.Equal(t, want.String(), got.Dec())
		}
		require.Nil(t, WrapNativeAmt(chainID, nil))
	}
}
