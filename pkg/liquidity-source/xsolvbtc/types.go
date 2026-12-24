package xsolvbtc

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
	XSolvBTC    string `json:"xSolvBTC"`
}

type PoolExtra struct {
	DepositAllowed  bool
	WithdrawFeeRate uint64
	MaxMultiplier   *uint256.Int
	Oracle          common.Address
	Nav             *uint256.Int
}

type Gas struct {
	Deposit  int64
	Withdraw int64
}

type SwapInfo struct {
	IsDeposit bool `json:"isDeposit"`
}
