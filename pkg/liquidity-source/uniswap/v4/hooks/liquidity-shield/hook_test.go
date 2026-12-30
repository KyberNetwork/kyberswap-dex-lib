package liquidityshield

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func TestLiquidityShieldHookFallbackBeforeSwap(t *testing.T) {
	hookAddr := common.HexToAddress("0x2aceC20899F7C7a75d4a9950912B41c5Fb3640c4")
	require.Contains(t, HookAddresses, hookAddr)

	extraBytes, err := json.Marshal(Extra{
		DefaultPoolFeePips:  500,
		MinFeePips:          100,
		MaxFeePips:          10000,
		ProtocolFeeShareBps: 1500,
	})
	require.NoError(t, err)

	h, ok := uniswapv4.GetHook(hookAddr, &uniswapv4.HookParam{
		HookAddress: hookAddr,
		HookExtra:   uniswapv4.HookExtra(extraBytes),
	})
	require.True(t, ok, "LiquidityShieldV4Hook should be registered in hook factory")
	assert.Equal(t, valueobject.ExchangeUniswapV4LiquidityShield, h.GetExchange())

	res, err := h.BeforeSwap(&uniswapv4.BeforeSwapParams{ZeroForOne: true})
	require.NoError(t, err)
	assert.Equal(t, uniswapv4.FeeAmount(500), res.SwapFee)
	assert.True(t, res.DeltaSpecified.IsZero())
	assert.True(t, res.DeltaUnspecified.IsZero())
}

func TestLiquidityShieldHookDefaultFallbackWhenExtraEmpty(t *testing.T) {
	hookAddr := common.HexToAddress("0x2aceC20899F7C7a75d4a9950912B41c5Fb3640c4")
	h, ok := uniswapv4.GetHook(hookAddr, &uniswapv4.HookParam{
		HookAddress: hookAddr,
	})
	require.True(t, ok)

	res, err := h.BeforeSwap(&uniswapv4.BeforeSwapParams{ZeroForOne: false})
	require.NoError(t, err)
	assert.Equal(t, DefaultFallbackFeePips, res.SwapFee)
}
