package hermes

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
)

func TestHookRegistered(t *testing.T) {
	t.Parallel()
	for _, addr := range HookAddresses {
		hook, ok := uniswapv4.GetHook(addr, nil)
		require.True(t, ok, addr.Hex())
		assert.Equal(t, string(exchange), hook.GetExchange())
	}
}

// The swapper's amounts are the sister pool's plain swap: only the gas budget is added.
func TestPassthroughQuotingWithGas(t *testing.T) {
	t.Parallel()
	hook, _ := uniswapv4.GetHook(HookAddresses[0], nil)
	for _, params := range []*uniswapv4.BeforeSwapParams{
		{CalcOut: true, ZeroForOne: true, AmountSpecified: big.NewInt(1e18)},
		{CalcOut: true, ZeroForOne: false, AmountSpecified: big.NewInt(1e18)},
		{CalcOut: false, ZeroForOne: true, AmountSpecified: big.NewInt(1e18)},
		{CalcOut: false, ZeroForOne: false, AmountSpecified: big.NewInt(1e18)},
	} {
		before, err := hook.BeforeSwap(params)
		require.NoError(t, err)
		require.NoError(t, uniswapv4.ValidateBeforeSwapResult(before))
		assert.Zero(t, before.DeltaSpecified.Sign())
		assert.Zero(t, before.DeltaUnspecified.Sign())
		assert.EqualValues(t, hookGas, before.Gas)

		after, err := hook.AfterSwap(&uniswapv4.AfterSwapParams{
			BeforeSwapParams: params,
			AmountIn:         big.NewInt(1e18),
			AmountOut:        big.NewInt(1e18),
		})
		require.NoError(t, err)
		require.NoError(t, uniswapv4.ValidateAfterSwapResult(after))
		assert.Zero(t, after.HookFee.Sign())
	}
}
