package overnightusdp

import "github.com/holiman/uint256"

type PoolMeta struct {
	Asset       string `json:"asset"`
	UsdPlus     string `json:"usdPlus"`
	BlockNumber uint64 `json:"blockNumber"`
}

type Extra struct {
	IsPaused  bool         `json:"isPaused"`
	BuyFee    *uint256.Int `json:"buyFee"`
	RedeemFee *uint256.Int `json:"redeemFee"`
}

type StaticExtra struct {
	AssetDecimals   int64 `json:"assetDecimals"`
	UsdPlusDecimals int64 `json:"usdPlusDecimals"`
}
