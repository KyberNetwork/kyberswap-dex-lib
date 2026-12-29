package ethervista

import "github.com/holiman/uint256"

type RPCStateData struct {
	Reserve0              *uint256.Int
	Reserve1              *uint256.Int
	RouterAddress         string
	BuyTotalFee           uint
	SellTotalFee          uint
	USDCToETHBuyTotalFee  *uint256.Int
	USDCToETHSellTotalFee *uint256.Int
}

type Extra struct {
	RouterAddress         string       `json:"routerAddress"`
	BuyTotalFee           uint         `json:"buyTotalFee"`
	SellTotalFee          uint         `json:"sellTotalFee"`
	USDCToETHBuyTotalFee  *uint256.Int `json:"usdcToETHBuyTotalFee"`
	USDCToETHSellTotalFee *uint256.Int `json:"usdcToETHSellTotalFee"`
}

type PoolMeta struct {
	RouterAddress   string `json:"routerAddress"`
	BlockNumber     uint64 `json:"blockNumber"`
	ApprovalAddress string `json:"approvalAddress,omitempty"`
}

type Gas struct {
	Swap int64
}
