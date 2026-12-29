package beets_ss

import (
	"github.com/holiman/uint256"
)

type Extra struct {
	TotalSupply   *uint256.Int `json:"total_supply"`
	TotalAssets   *uint256.Int `json:"total_asset"`
	DepositPaused bool         `json:"deposit_paused"`
}

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
}

type Gas struct {
	Swap int64
}
