package clearv2

import "errors"

const (
	DexType = "clear-v2"

	// defaultGas is the mean gas_used of rebalanceSwap through the executor (see NOTES).
	defaultGas = 150_000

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
