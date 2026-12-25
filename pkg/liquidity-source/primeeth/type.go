package primeeth

import (
	"github.com/holiman/uint256"
)

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
	DepositPool string `json:"depositPool"`
	WETH        string `json:"weth"`
}

type PoolExtra struct {
	Paused              bool         `json:"paused"`
	TotalAssetDeposit   *uint256.Int `json:"totalAssetDeposit"`
	DepositLimitByAsset *uint256.Int `json:"depositLimitByAsset"`
	MinAmountToDeposit  *uint256.Int `json:"minAmountToDeposit"`
	PrimeETHPrice       *uint256.Int `json:"primeETHPrice"`
}

type Gas struct {
	Deposit int64
}
