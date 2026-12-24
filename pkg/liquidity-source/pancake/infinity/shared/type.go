package shared

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type QuoterConfig struct {
	QuoterAddress string
}

type PoolKey struct {
	Currency0   common.Address `abi:"currency0"`
	Currency1   common.Address `abi:"currency1"`
	Hooks       common.Address `abi:"hooks"`
	PoolManager common.Address `abi:"poolManager"`
	Fee         uint32         `abi:"fee"`
	Parameters  common.Hash    `abi:"parameters"`
}

type QuoteExactSingleParams struct {
	PoolKey     PoolKey      `abi:"poolKey"`
	ZeroForOne  bool         `abi:"zeroForOne"`
	ExactAmount *uint256.Int `abi:"exactAmount"`
	HookData    []byte       `abi:"hookData"`
}

type QuoteResult struct {
	AmountOut   *uint256.Int `abi:"amountOut"`
	GasEstimate *uint256.Int `abi:"gasEstimate"`
}
