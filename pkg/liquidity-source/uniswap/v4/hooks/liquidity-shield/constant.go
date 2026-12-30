package liquidityshield

import (
	"github.com/ethereum/go-ethereum/common"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
)

const (
	// DefaultFallbackFeePips is the Mainnet calm fallback fee (5 bps = 500 pips)
	// applied by LiquidityShieldV4Hook.beforeSwap when hookData is empty or invalid.
	DefaultFallbackFeePips = uniswapv4.FeeAmount(500)

	// CanonicalHookDataLength is the ABI-encoded length of (DynamicFeeOverride, bytes65)
	// required for signed EIP-712 dynamic fee overrides.
	CanonicalHookDataLength = 384
)

var (
	// HookAddresses lists verified LiquidityShieldV4Hook deployments (bitmask 0x00C4).
	HookAddresses = []common.Address{
		// Ethereum Mainnet
		common.HexToAddress("0x2aceC20899F7C7a75d4a9950912B41c5Fb3640c4"),
	}
)
