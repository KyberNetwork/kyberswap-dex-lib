package reth

import (
	"github.com/holiman/uint256"
)

type PoolMeta struct {
	BlockNumber     uint64 `json:"blockNumber"`
	ApprovalAddress string `json:"approvalAddress,omitempty"`
	DAOSettings     string `json:"daoSettings,omitempty"`
}

type PoolExtra struct {
	DepositEnabled         bool         `json:"d,omitempty"`
	MinimumDeposit         *uint256.Int `json:"m,omitempty"`
	MaximumDepositPoolSize *uint256.Int `json:"p,omitempty"`
	AssignDepositsEnabled  bool         `json:"a,omitempty"`
	DepositFee             *uint256.Int `json:"f,omitempty"`
	Balance                *uint256.Int `json:"b,omitempty"`
	EffectiveCapacity      *uint256.Int `json:"c,omitempty"`
	TotalETHBalance        *uint256.Int `json:"e,omitempty"`
	TotalRETHSupply        *uint256.Int `json:"s,omitempty"`
	ExcessBalance          *uint256.Int `json:"x,omitempty"`
	RETHBalance            *uint256.Int `json:"r,omitempty"`
}
