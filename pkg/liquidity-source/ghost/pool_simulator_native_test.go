package ghost

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	poolPkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// TestCalcAmtOutGolden pins outputs to the hand-worked values in TestCalcAmountOut, so a core math change fails.
func TestCalcAmtOutGolden(t *testing.T) {
	t.Parallel()

	sim, err := NewPoolSimulator(makePool(10_000, 5_000_000, 10_000_000_000, "2", "1"))
	require.NoError(t, err)

	res, err := sim.CalcAmtOut(poolPkg.CalcAmtOutParams{
		TokenAmountIn: poolPkg.TokenAmt{Token: token0, Amount: *uint256.NewInt(1_000_000)},
		TokenOut:      token1,
	})
	require.NoError(t, err)
	require.Equal(t, "1998002", res.TokenAmountOut.Amount.Dec())
}
