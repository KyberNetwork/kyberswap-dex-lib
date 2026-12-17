package pool

import (
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

type legacyExactOutFake struct{ legacyFake }

func (p *legacyExactOutFake) CalcAmountIn(params CalcAmountInParams) (*CalcAmountInResult, error) {
	return &CalcAmountInResult{
		TokenAmountIn:           &TokenAmount{Token: params.TokenIn, Amount: params.TokenAmountOut.Amount},
		RemainingTokenAmountOut: &TokenAmount{Token: params.TokenAmountOut.Token, Amount: big.NewInt(1)},
		Gas:                     11, SwapInfo: "swap",
	}, nil
}

func TestAsCalcAmtIn(t *testing.T) {
	_, ok := AsCalcAmtIn(AsIPoolSim(&legacyFake{}))
	require.False(t, ok, "exact-in only pools need approximation")

	native := &struct {
		IPoolSim
		ICalcAmtIn
	}{}
	exact, ok := AsCalcAmtIn(native)
	require.True(t, ok)
	require.Same(t, native, exact)

	exact, ok = AsCalcAmtIn(AsIPoolSim(&legacyExactOutFake{}))
	require.True(t, ok)
	result, err := exact.CalcAmtIn(CalcAmtInParams{
		TokenIn: "a", TokenAmountOut: TokenAmt{Token: "b", Amount: *uint256.NewInt(42)},
	})
	require.NoError(t, err)
	require.Equal(t, &TokenAmt{Token: "a", Amount: *uint256.NewInt(42)}, result.TokenAmountIn)
	require.Equal(t, &TokenAmt{Token: "b", Amount: *uint256.NewInt(1)}, result.RemainingTokenAmountOut)
	require.Equal(t, int64(11), result.Gas)
	require.Equal(t, "swap", result.SwapInfo)
}
