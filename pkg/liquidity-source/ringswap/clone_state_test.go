package ringswap

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// TestCloneStateIsIndependent checks that UpdateState on a clone does not change the original reserves.
func TestCloneStateIsIndependent(t *testing.T) {
	t.Parallel()
	orig := &PoolSimulator{
		fee:          uint256.NewInt(3),
		feePrecision: uint256.NewInt(1000),
	}
	orig.Info.Tokens = []string{"0xaaa", "0xbbb"}
	orig.Info.Reserves = []uint256.Int{*uint256.NewInt(1000), *uint256.NewInt(2000)}

	c := orig.CloneState().(*PoolSimulator)
	c.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: "0xaaa", Amount: *uint256.NewInt(10)},
		TokenAmountOut: pool.TokenAmt{Token: "0xbbb", Amount: *uint256.NewInt(20)},
	})

	require.Equal(t, uint64(1980), c.Info.Reserves[1].Uint64(), "clone reserve not updated")
	require.Equal(t, uint64(1000), orig.Info.Reserves[0].Uint64(), "original reserve 0 changed")
	require.Equal(t, uint64(2000), orig.Info.Reserves[1].Uint64(), "original reserve 1 changed")
}
