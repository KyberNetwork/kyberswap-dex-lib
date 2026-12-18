package dexT1

import (
	"math/big"

	"github.com/holiman/uint256"
	"github.com/pkg/errors"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

const (
	DexType = "fluid-dex-t1"

	// DexReservesResolver methods

	DRRMethodGetAllPoolsReservesAdjusted = "getAllPoolsReservesAdjusted"
	DRRMethodGetPoolReservesAdjusted     = "getPoolReservesAdjusted"
	DRRMethodGetDexPricesAndExchange     = "getDexPricesAndExchangePrices"

	// DexT1Pool methods
	PoolMethodConstantsView = "constantsView"

	// TokenMethodDecimals - ERC20 Token methods
	TokenMethodDecimals  = "decimals"
	TokenMethodBalanceOf = "balanceOf"

	// SRMethodReadFromStorage - StorageRead methods
	SRMethodReadFromStorage = "readFromStorage"

	// multicall3Address is the canonical Multicall3 deployment (same address on every chain),
	// used only for getCurrentBlockTimestamp / getEthBalance inside the refresh aggregate.
	multicall3Address = "0xcA11bde05977b3631167028862bE2a173976CA11"

	DexAmountsDecimals = 12

	FeePercentPrecision float64 = 1e4

	// Uniswap takes total gas of 125k = 21k base gas & 104k swap (this is when user has token balance)
	// Fluid takes total gas of 175k = 21k base gas & 154k swap (this is when user has token balance),
	// with ETH swaps costing less (because no WETH conversion)
	defaultGas = 155433
)

var (
	MaxPriceDiff     = big.NewInt(5)      // 5%
	MinSwapLiquidity = big.NewInt(0.85e4) // on-chain we use 1e4 but use extra buffer to avoid reverts

	SixDecimals   = big.NewInt(1e6)
	TwoDecimals   = big.NewInt(1e2)
	EightDecimals = big.NewInt(1e8)

	bI1e18 = bignumber.TenPowInt(18)
	u1e18  = uint256.NewInt(1e18)
	bI1e27 = bignumber.TenPowInt(27)

	bX96  = new(big.Int).Lsh(big.NewInt(1), 96)
	bX128 = new(big.Int).Lsh(big.NewInt(1), 128)
)

var (
	ErrInvalidAmountIn  = errors.New("invalid amountIn")
	ErrAmountInTooSmall = errors.WithMessage(pool.ErrSwapAmountBelowMin, "amountIn too small")
	ErrInvalidAmountOut = errors.New("invalid amount out")

	ErrInsufficientReserve    = errors.New("insufficient reserve: tokenOut amount exceeds reserve")
	ErrSwapAndArbitragePaused = errors.New("51043")

	ErrInsufficientWithdrawable = errors.New("insufficient reserve: tokenOut amount exceeds withdrawable limit")
	ErrInsufficientBorrowable   = errors.New("insufficient reserve: tokenOut amount exceeds borrowable limit")

	// ErrInsufficientLiquidityBalance mirrors the operate transfer-out revert: the swap's tokenOut
	// amount exceeds the Liquidity layer's actual token balance (the resolver caps limits by it).
	ErrInsufficientLiquidityBalance = errors.New("insufficient reserve: tokenOut amount exceeds liquidity layer balance")

	ErrInsufficientMaxPrice = errors.New("insufficient reserve: tokenOut amount exceeds max price limit")

	// ErrSwapInLimitingAmounts mirrors DexT1__SwapInLimitingAmounts (51045): the adjusted input exceeds
	// 50% of the combined collateral+debt imaginary input reserves (poolT1 coreModule/main.sol _swapIn).
	ErrSwapInLimitingAmounts = errors.New("51045")

	// ErrPaybackExceedsDebt mirrors the Liquidity layer Panic(0x11): a debt-pool swap pays back more
	// of the input token than the pool's borrow balance, underflowing userBorrow in _borrowOrPayback.
	ErrPaybackExceedsDebt = errors.New("payback amount exceeds pool debt")

	ErrVerifyReservesRatiosInvalid = errors.New("invalid reserves ratio")

	// ErrOperateAmountInsufficient mirrors UserModule__OperateAmountInsufficient: the operate amount is
	// so small that the BigMath-rounded user position / total would not change.
	ErrOperateAmountInsufficient = errors.New("operate amount insufficient to change storage")

	// ErrUserNotDefined mirrors UserModule__UserNotDefined: a non-zero operate on an all-zero user word.
	ErrUserNotDefined = errors.New("liquidity user not defined for token")

	// ErrUserPaused mirrors UserModule__UserPaused (11002): the user supply/borrow word's pause mode
	// (bits 254-255) blocks this operate direction. Mode 1 = withdraw/payback, 2 = all, 3 = supply/borrow.
	ErrUserPaused = errors.New("11002")

	// ErrReservesMathPanic mirrors the chain's arithmetic panic when deriving reserves (e.g. zero debt).
	ErrReservesMathPanic = errors.New("arithmetic panic deriving reserves")

	// ErrOperateAmountTooSmall mirrors UserModule__OperateAmountTooSmall (11024): a non-zero operate
	// leg whose native amount is below the token's _minOperateAmount.
	ErrOperateAmountTooSmall = errors.New("11024")

	// ErrTokenDecimalsOutOfRange mirrors UserModule__TokenDecimalsOutOfRange (11026): the config's
	// token-decimals field is outside [6,18] or the unrewritten value 10.
	ErrTokenDecimalsOutOfRange = errors.New("11026")

	// ErrUtilizationCapReached mirrors DexT1__LiquidityLayerTokenUtilizationCapReached (51011): the
	// out token's stored liquidity-layer utilization exceeds the pool's dex utilization limit.
	ErrUtilizationCapReached = errors.New("51011")

	// ErrChainStateIncomplete fails a refresh closed when a required Liquidity read returned zero
	// (e.g. a failed batch sub-call), instead of building a state that divides by a zero price.
	ErrChainStateIncomplete = errors.New("chain state incomplete: a required liquidity read failed")

	// ErrLazyBatchIncomplete fails a lazy refresh closed when any batched RPC call did not deliver a
	// result (a failed eth_call leaves the consumer's result nil and its unpack errors), instead of
	// building state from the pre-allocated zero outputs of the calls that never ran.
	ErrLazyBatchIncomplete = errors.New("lazy batch incomplete: a batched RPC call failed")

	// ErrOracleUpdateHugeSwapDiff mirrors DexT1__OracleUpdateHugeSwapDiff (51040): _priceDiffCheck
	// rejects a swap whose new price differs from the stored oracle price by more than 5% (5e16 of
	// 1e18). Allows a rise <= 5.263% or a fall <= 4.7619% relative to the stored price.
	ErrOracleUpdateHugeSwapDiff = errors.New("51040")

	// ErrCenterPriceOutOfRange mirrors DexT1__CenterPriceOutOfRange (51052): on a second swap in the
	// same block the center price must stay within +/-1e-8 of the stored center price.
	ErrCenterPriceOutOfRange = errors.New("51052")

	// ErrOperateAmountRatioExcess mirrors UserModule__OperateAmountRatioExcess (11017): an operate
	// delta above 2^80 raw that also exceeds half the existing total (withdraw/payback) or 10,000x
	// the existing total (deposit/borrow) reverts in _checkMaxOperateAmountRatio.
	ErrOperateAmountRatioExcess = errors.New("11017")
)
