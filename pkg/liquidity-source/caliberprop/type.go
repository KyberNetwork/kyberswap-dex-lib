package caliberprop

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type StaticExtra struct {
	Address string `json:"a"`
}

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
	Address     string `json:"a"`
}

type quoteCallArg struct {
	PairId   [32]byte
	TokenIn  common.Address
	TokenOut common.Address
	AmountIn *uint256.Int
}

type quoteCallResult struct {
	AmountOut *uint256.Int
	Success   bool
}
