package gateway

import (
	"errors"

	pkgerrors "github.com/pkg/errors"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const (
	DexType = "infinifi-gateway"

	// ERC20 methods
	erc20TotalSupplyMethod = "totalSupply"

	// ERC4626 methods (for siUSD StakedToken)
	erc4626TotalAssetsMethod = "totalAssets" // Get total iUSD in siUSD vault

	// LockingController methods (for liUSD buckets)
	lockingControllerBucketsMethod = "buckets" // Get bucket data (shareToken, totalReceiptTokens, multiplier)

	// CoreControlled methods
	coreControlledPausedMethod = "paused"
	defaultReserves            = "100000000000000"

	// InfiniFiGateway methods
	gatewayGetAddressMethod = "getAddress"
	redeemControllerName    = "redeemController"

	// RedeemController methods
	redeemControllerLiquidityMethod           = "liquidity"
	redeemControllerQueueLengthMethod         = "queueLength"
	redeemControllerReceiptToAssetMethod      = "receiptToAsset"
	redeemControllerMinRedemptionAmountMethod = "minRedemptionAmount"
	redeemControllerBeforeRedeemHookMethod    = "beforeRedeemHook"

	// BeforeRedeemHook methods
	hookManualRebalancerMethod = "manualRebalancer"
	hookFarmRegistryMethod     = "farmRegistry"

	// Farm / FarmRegistry methods
	farmLiquidityMethod      = "liquidity"
	farmRegistryIsFarmMethod = "isFarm"

	// Gas estimates
	gasMint             int64 = 1002480 // USDC → iUSD
	gasStake            int64 = 171489  // iUSD → siUSD
	gasUnstake          int64 = 2443171 // siUSD → iUSD
	gasRedeem           int64 = 3608595 // iUSD → USDC
	gasCreatePosition   int64 = 155769  // iUSD → liUSD (lock)
	gasMintAndStake     int64 = 1147226 // USDC → siUSD (combined)
	gasMintAndLock      int64 = 1114675 // USDC → liUSD (combined)
	gasUnstakeAndRedeem int64 = 4431817 // siUSD → USDC (combined)
)

var (
	ErrContractPaused   = errors.New("contract paused")
	ErrOverflow         = errors.New("overflow")
	ErrSwapNotSupported = errors.New("swap path not supported")

	// redeem path
	ErrRedemptionQueued      = errors.New("redemption queue is not empty")
	ErrRedeemStateUnreadable = errors.New("redeem state could not be read")
	ErrRedeemAmountTooLow    = pkgerrors.WithMessage(pool.ErrSwapAmountBelowMin, "redeem amount below minimum")
)
