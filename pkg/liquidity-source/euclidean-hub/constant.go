package euclideanhub

import (
	"errors"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = valueobject.ExchangeEuclideanHub

	methodGetFullHubSnapshot = "getFullHubSnapshot"

	// Gas benchmarks calibrated from Foundry + live HyperEVM Chain ID 999 execution:
	//   - 1-hop quote <-> volatile with active ERC-4626 idle vault: ~125k gas
	//   - Direct cross-asset volatile <-> volatile (0 intermediate USDC transfers): ~160k gas
	//   - Rare whale JIT ERC-4626 vault pull surcharge: +80k gas
	defaultGasOneHop   int64 = 125_000
	defaultGasCross    int64 = 160_000
	defaultGasJitVault int64 = 80_000

	jumpDecayWindow   uint64 = 60
	maxInstantJumpPPM uint64 = 50_000
	maxBasisTrackPPM  int64  = 5_000
)

var (
	ErrSwapsPaused           = errors.New("euclidean-hub: swaps paused")
	ErrZeroAmount            = errors.New("euclidean-hub: zero amount")
	ErrSameToken             = errors.New("euclidean-hub: same token")
	ErrAssetNotActive        = errors.New("euclidean-hub: asset not active")
	ErrInvalidAmountIn       = errors.New("euclidean-hub: invalid amountIn")
	ErrInsufficientLiquidity = errors.New("euclidean-hub: insufficient liquidity")
	ErrTradeSizeExceeded     = errors.New("euclidean-hub: trade size exceeded")
	ErrOracleUnavailable     = errors.New("euclidean-hub: oracle unavailable")
	ErrOracleSpreadTooWide   = errors.New("euclidean-hub: oracle spread too wide")
	ErrMissingConfig         = errors.New("euclidean-hub: hubAddress and lensAddress are required")

	uBPS               = uint256.NewInt(10_000)
	uPPM               = uint256.NewInt(1_000_000)
	uWAD               = uint256.MustFromDecimal("1000000000000000000")
	uMaxSingleTradePPM = uint256.NewInt(250_000)
	uMaxTotalSpreadPPM = uint256.NewInt(100_000)
	uOneNineNine       = uint256.NewInt(199)
	uTwoHundred        = uint256.NewInt(200)
)
