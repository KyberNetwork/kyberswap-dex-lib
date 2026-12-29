package v1

import (
	"github.com/holiman/uint256"
)

type StaticExtra struct {
	BondingAddress string `json:"bondingAddress"`
}

type Extra struct {
	GradThreshold *uint256.Int `json:"gradThreshold"`
	KLast         *uint256.Int `json:"kLast"`
	BuyTax        *uint256.Int `json:"buyTax"`
	SellTax       *uint256.Int `json:"sellTax"`
	ReserveA      *uint256.Int `json:"reserveA"`
	ReserveB      *uint256.Int `json:"reserveB"`
}

type SwapInfo struct {
	IsBuy          bool         `json:"isBuy"`
	BondingAddress string       `json:"bondingAddress"`
	TokenAddress   string       `json:"tokenAddress"`
	NewReserveA    *uint256.Int `json:"-"`
	NewReserveB    *uint256.Int `json:"-"`
	NewBalanceA    *uint256.Int `json:"-"`
	NewBalanceB    *uint256.Int `json:"-"`
}

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
}

type Gas struct {
	Swap int64
}
