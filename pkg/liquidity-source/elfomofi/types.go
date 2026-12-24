package elfomofi

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type StaticExtra struct {
	FactoryAddress string `json:"factoryAddress"`
}

// CumulativeLevel is a helper probe, denominated in the tokens' raw units.
type CumulativeLevel struct {
	AmountIn  *uint256.Int
	AmountOut *uint256.Int
}

// HelperOrderbook is getOrderbook(base, quote)'s first return value.
// Asks spend quote for base; bids spend base for quote.
type HelperOrderbook struct {
	Base                common.Address
	Quote               common.Address
	AskCumulativeLevels []CumulativeLevel
	BidCumulativeLevels []CumulativeLevel
	BalanceBase         *uint256.Int
	BalanceQuote        *uint256.Int
}

// The helper has three return values; ethrpc decodes them into one struct.
type getOrderbookResult struct {
	Book           HelperOrderbook
	BlockNumber    *uint256.Int
	BlockTimestamp *uint256.Int
}
