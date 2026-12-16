package deli

import "errors"

var (
	// ErrGaugeLiquidity is returned for a swap whose final price takes a gauge's liquidity out of uint128
	// (SafeCastOverflow in pokePool).
	ErrGaugeLiquidity = errors.New("swap overflows the gauge liquidity")
	// ErrGaugeUnknown is returned for a swap that moves a gauge across ticks the tracker did not read.
	ErrGaugeUnknown = errors.New("swap leaves the tracked gauge ticks")
	// ErrPartialFill is DeliHook's Slippage(): the pool must consume the whole input.
	ErrPartialFill = errors.New("pool does not fill the whole input")
	// ErrInsufficientLiquidity: the constant-product reserves are empty or do not cover the amount out.
	ErrInsufficientLiquidity = errors.New("insufficient liquidity")
	ErrInvalidFee            = errors.New("invalid fee")
	ErrOverflow              = errors.New("amount overflow")
	ErrZeroAmountOut         = errors.New("zero amount out")
)
