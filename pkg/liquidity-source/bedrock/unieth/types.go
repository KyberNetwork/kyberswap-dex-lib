package unieth

import (
	"github.com/holiman/uint256"
)

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
}

type PoolExtra struct {
	Paused         bool         `json:"paused"`
	TotalSupply    *uint256.Int `json:"totalSupply"`
	CurrentReserve *uint256.Int `json:"currentReserve"`
}

type Gas struct {
	Mint int64
}
