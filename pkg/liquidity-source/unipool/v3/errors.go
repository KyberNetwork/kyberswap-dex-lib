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
	// ErrInsufficientLiquidity: the pair refuses every input CalcAmountIn's search tries first, the input at the pair's
	// spot price, its halves and its doubles up to 2^31 times it (see accepted). Once one of them is accepted, an ask
	// the pair cannot fill whole is answered with a partial fill instead.
	ErrInsufficientLiquidity = errors.New("insufficient liquidity")
)
