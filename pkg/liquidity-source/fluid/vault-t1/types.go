package vaultT1

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type SwapPath struct {
	Protocol common.Address `json:"protocol"`
	TokenIn  common.Address `json:"tokenIn"`
	TokenOut common.Address `json:"tokenOut"`
}

type SwapData struct {
	InAmt      *uint256.Int `json:"inAmt"`
	OutAmt     *uint256.Int `json:"outAmt"`
	WithAbsorb bool         `json:"withAbsorb"`
	Ratio      *uint256.Int `json:"ratio"`
}

type Swap struct {
	Path SwapPath `json:"path"`
	Data SwapData `json:"data"`
}

type PoolMeta struct {
	BlockNumber     uint64 `json:"blockNumber"`
	ApprovalAddress string `json:"approvalAddress,omitempty"`
}

type PoolExtra struct {
	WithAbsorb bool         `json:"withAbsorb"`
	Ratio      *uint256.Int `json:"ratio"`
}

type Gas struct {
	Liquidate int64
}

type StaticExtra struct {
	VaultLiquidationResolver string `json:"vaultLiquidationResolver"`
	HasNative                bool   `json:"hasNative"`
}
