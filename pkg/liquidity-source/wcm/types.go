package wcm

import (
	"github.com/holiman/uint256"
)

type Gas struct {
	Base  int64
	Level int64
}

type OrderBookLevel struct {
	Price    *uint256.Int `json:"price"`
	Quantity *uint256.Int `json:"quantity"`
}

type OrderBook struct {
	Bids []OrderBookLevel `json:"bids"`
	Asks []OrderBookLevel `json:"asks"`
}

type StaticExtra struct {
	Router                   string `json:"router"`
	BuyTokenPositionDecimals uint8  `json:"buyTokenPositionDecimals,omitempty"`
	PayTokenPositionDecimals uint8  `json:"payTokenPositionDecimals,omitempty"`
}

type Extra struct {
	OrderBook          OrderBook    `json:"orderBook"`
	MinOrderQuantity   *uint256.Int `json:"minOrderQuantity"`
	TakerFeeMultiplier *uint256.Int `json:"takerFeeMultiplier"`
	FromMaxFee         *uint256.Int `json:"fromMaxFee"`
	ToMaxFee           *uint256.Int `json:"toMaxFee"`
	IsHalted           bool         `json:"isHalted"`
}

type SwapInfo struct {
	IsBuy          bool         `json:"isBuy"`
	ExecutedLevels int          `json:"executedLevels"`
	GrossBase      *uint256.Int `json:"grossBase"`
	GrossQuote     *uint256.Int `json:"grossQuote"`
}

type Metadata struct {
	// (min(tokenId1,tokenId2)<<32) | max(tokenId1,tokenId2)
	SeenPairKeys []uint64 `json:"seenPairKeys"`
}
