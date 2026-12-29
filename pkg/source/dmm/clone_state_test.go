package dmm

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// TestCloneStateIsIndependent checks that UpdateState on a clone changes neither the original's reserves
// nor its virtual reserves.
func TestCloneStateIsIndependent(t *testing.T) {
	t.Parallel()
	orig := &PoolSimulator{VReserves: []uint256.Int{*uint256.NewInt(500), *uint256.NewInt(600)}}
	orig.Info = pool.SimInfo{Tokens: []string{"0xaaa", "0xbbb"},
		Reserves: []uint256.Int{*uint256.NewInt(1000), *uint256.NewInt(2000)}}

	c := orig.CloneState().(*PoolSimulator)
	c.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: "0xaaa", Amount: *uint256.NewInt(10)},
		TokenAmountOut: pool.TokenAmt{Token: "0xbbb", Amount: *uint256.NewInt(20)},
	})

	require.Equal(t, uint64(1000), orig.Info.Reserves[0].Uint64(), "original reserve 0 changed")
	require.Equal(t, uint64(2000), orig.Info.Reserves[1].Uint64(), "original reserve 1 changed")
	require.Equal(t, uint64(500), orig.VReserves[0].Uint64(), "original vreserve 0 changed")
	require.Equal(t, uint64(600), orig.VReserves[1].Uint64(), "original vreserve 1 changed")
	require.Equal(t, uint64(510), c.VReserves[0].Uint64(), "clone vreserve 0 not updated")
}
