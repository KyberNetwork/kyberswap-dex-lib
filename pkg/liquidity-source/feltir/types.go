package feltir

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type Extra struct {
	Samples [2][][2]*uint256.Int `json:"samples"` // [tokenInIndex][]{amountIn, amountOut}
}

type StaticExtra struct {
	FeltirAddress string `json:"feltirAddress"`
}

type PoolMetaInfo struct {
	BlockNumber   uint64 `json:"blockNumber"`
	FeltirAddress string `json:"feltirAddress"`
}

type PoolRPC struct {
	PoolId *uint256.Int   `json:"poolId"`
	Token0 common.Address `json:"token0"`
	Token1 common.Address `json:"token1"`
}
