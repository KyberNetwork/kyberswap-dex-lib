package saddle

import (
	"errors"
)

const (
	DexTypeSaddle = "saddle"

	poolMethodSwapStorage     = "swapStorage"
	poolMethodGetTokenBalance = "getTokenBalance"

	erc20MethodTotalSupply = "totalSupply"

	zeroSrting = "0"

	MaxLoopLimit = 256
)

var (
	DefaultGas    = Gas{Swap: 130000, AddLiquidity: 280000, RemoveLiquidity: 150000}
	ErrPoolPaused = errors.New("pool is paused")

	errMissingState = errors.New("missing pool state: an RPC call failed")
)
