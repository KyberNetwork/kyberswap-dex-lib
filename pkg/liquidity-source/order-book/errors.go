package orderbook

import (
	"github.com/pkg/errors"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

var (
	ErrLevelsTooOld          = errors.WithMessage(pool.ErrUnsupported, "levels too old")
	ErrInvalidToken          = errors.New("invalid token")
	ErrEmptyLevels           = errors.New("empty price levels")
	ErrNoSwapLimit           = errors.New("swap limit is required for PMM pools")
	ErrSwapLimitExceeded     = errors.New("swap limit exceeded")
	ErrInvalidAmountIn       = errors.WithMessage(pool.ErrSwapAmountBelowMin, "amountIn is less than lowest price level")
	ErrInsufficientLiquidity = errors.New("amountIn is greater than total price levels")
	ErrAmountOutOverflow     = errors.New("amountOut overflows uint256")
	ErrAmountInOverflow      = errors.New("amountIn overflows uint256")
)
