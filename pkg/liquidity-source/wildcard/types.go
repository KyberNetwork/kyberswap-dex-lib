package wildcard

import "github.com/holiman/uint256"

type Extra struct {
	Rates    []*uint256.Int      `json:"rates"`
	IsNative []bool              `json:"isNative"`
	Samples  [][][2]*uint256.Int `json:"samples"` // [2]*uint256.Int = [amountIn, amountOut]
}

type PoolExtra struct {
	TokenInIsNative  bool   `json:"tokenInIsNative"`
	TokenOutIsNative bool   `json:"tokenOutIsNative"`
	BlockNumber      uint64 `json:"blockNumber"`
}
