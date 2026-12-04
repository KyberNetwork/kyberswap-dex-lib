package unipoolv3

import "errors"

var (
	ErrInvalidConfig    = errors.New("invalid config")
	ErrInvalidToken     = errors.New("invalid token")
	ErrInvalidAmountIn  = errors.New("invalid amount in")
	ErrInvalidAmountOut = errors.New("invalid amount out")
	// ErrStateMissing: the pool has no tracked state (not tracked yet, or its pair is refused by the tracker).
	ErrStateMissing = errors.New("pool state missing")
	// ErrUnsupportedImplementation: the state was read from a pair whose implementation is not the code this source
	// ports.
	ErrUnsupportedImplementation = errors.New("unsupported pair implementation")
	// ErrInsufficientLiquidity: no input of the pair's range delivers the requested output.
	ErrInsufficientLiquidity = errors.New("insufficient liquidity")
)
