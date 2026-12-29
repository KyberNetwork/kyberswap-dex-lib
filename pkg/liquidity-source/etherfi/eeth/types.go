package eeth

import (
	"github.com/holiman/uint256"
)

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
	Pool        string `json:"pool"`
	EETHToken   string `json:"eethToken"`
}

type PoolExtra struct {
	TotalPooledEther *uint256.Int `json:"totalPooledEther"`
	TotalShares      *uint256.Int `json:"totalShares"`
}
