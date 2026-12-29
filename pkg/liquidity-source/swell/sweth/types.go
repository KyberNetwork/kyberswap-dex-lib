package sweth

import (
	"github.com/holiman/uint256"
)

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
}

type PoolExtra struct {
	Paused         bool         `json:"paused"`
	SWETHToETHRate *uint256.Int `json:"swETHToETHRate"`
}
