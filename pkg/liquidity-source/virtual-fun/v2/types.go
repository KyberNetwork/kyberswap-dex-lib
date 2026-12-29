package v2

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type StaticExtra struct {
	Bonding string `json:"bA"`
	Router  string `json:"r"`
}

type Extra struct {
	Trading                    bool         `json:"t"`
	LaunchExecuted             bool         `json:"lE"`
	GradThreshold              *uint256.Int `json:"gT"`
	KLast                      *uint256.Int `json:"kL"`
	BuyTax                     *uint256.Int `json:"bTx"`
	SellTax                    *uint256.Int `json:"sTx"`
	ReserveA                   *uint256.Int `json:"rA"`
	ReserveB                   *uint256.Int `json:"rB"`
	AntiSniperBuyTaxStartValue *uint256.Int `json:"aV"`
	TaxStartTime               *uint256.Int `json:"tST"`
	StartTime                  *uint256.Int `json:"sT"`
	Graduated                  bool         `json:"g,omitempty"`
	IsXLaunch                  bool         `json:"xL,omitempty"`
}

type SwapInfo struct {
	Bonding     string `json:"bondingAddress"`
	newReserveA *uint256.Int
	newReserveB *uint256.Int
	newBalanceA *uint256.Int
	newBalanceB *uint256.Int
	graduated   bool
}

type PoolMeta struct {
	BlockNumber     uint64 `json:"blockNumber"`
	ApprovalAddress string `json:"approvalAddress"`
}

type BondingTokenInfoData struct {
	Token        common.Address
	Name         string
	InternalName string
	Ticker       string
	Supply       *uint256.Int
	Price        *uint256.Int
	MarketCap    *uint256.Int
	Liquidity    *uint256.Int
	Volume       *uint256.Int
	Volume24H    *uint256.Int
	PrevPrice    *uint256.Int
	LastUpdated  *uint256.Int
}

type BondingTokenInfo struct {
	Creator          common.Address
	Token            common.Address
	Pair             common.Address
	AgentToken       common.Address
	Data             BondingTokenInfoData
	Description      string
	Image            string
	Twitter          string
	Telegram         string
	Youtube          string
	Website          string
	Trading          bool
	TradingOnUniswap bool
	ApplicationId    *uint256.Int
	InitialPurchase  *uint256.Int
	VirtualId        *uint256.Int
	LaunchExecuted   bool
}
