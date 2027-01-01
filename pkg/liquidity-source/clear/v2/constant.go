package clearv2

import "errors"

const (
	DexType = "clear-v2"

	// Mean gas_used of the rebalanceSwap call itself, from Tenderly simulations of the executor:
	// base 174705 (USDC to USDT) and 155802 (USDT to USDC); meta 399855 (USDG to bLP) and 383400
	// (bLP to USDG). A meta reserve also reads the base reserve and the oracle.
	baseGas = 165_253
	metaGas = 391_627

	// reserveTypeMeta is ClearReserveFactory.ReserveType.META_RESERVE.
	reserveTypeMeta = 1

	bps = 10_000
	// maxBits bounds every amount and state value so the plain Mul chains in math.go (at most
	// 100 + 60 + 67 bits) stay below 2^256.
	maxBits = 100
)

var (
	ErrInvalidToken   = errors.New("invalid token")
	ErrInvalidAmount  = errors.New("invalid amount")
	ErrInvalidBase    = errors.New("invalid base reserve")
	ErrInvalidState   = errors.New("invalid reserve state")
	ErrPaused         = errors.New("reserve paused")
	ErrStaleOracle    = errors.New("oracle price expired")
	ErrNotTriggered   = errors.New("rebalance not open for this direction")
	ErrOvershoot      = errors.New("rebalance overshoots tokenIn target")
	ErrExceedsMax     = errors.New("amountIn above maxRebalanceAmountIn")
	ErrZeroPrice      = errors.New("zero redemption price")
	ErrInsolvent      = errors.New("reserve insolvent")
	ErrInsufficient   = errors.New("insufficient reserve balance")
	ErrIouUndercollat = errors.New("iou undercollateralized after swap")
	ErrZeroOut        = errors.New("zero amount out")
)
