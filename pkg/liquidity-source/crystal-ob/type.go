package crystalob

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

// Level is [price, orderSize...] with orders in fill (FIFO) order.
// Bid sizes are in quote, ask sizes in base.
type Level []*uint256.Int

type Extra struct {
	Bids        []Level      `json:"b,omitempty"`
	Asks        []Level      `json:"a,omitempty"`
	ReserveQ    *uint256.Int `json:"rq,omitempty"` // nil when the AMM is disabled
	ReserveB    *uint256.Int `json:"rb,omitempty"`
	TakerFee    uint64       `json:"tf"`
	MakerRebate uint64       `json:"mr"`
}

type StaticExtra struct {
	MarketType  uint64       `json:"t"`
	ScaleFactor *uint256.Int `json:"s"`
	TickSize    *uint256.Int `json:"ts"`
	MaxPrice    *uint256.Int `json:"mp"`
	Router      string       `json:"r"`
	HasNative   bool         `json:"n,omitempty"` // a token is Crystal.weth, so swap() takes native
}

// MetaInfo keeps pool.MetaInfo's approvalAddress key, which the encoder reads as the router.
type MetaInfo struct {
	ApprovalAddress string `json:"approvalAddress"`
	HasNative       bool   `json:"n,omitempty"`
	BlockNumber     uint64 `json:"blockNumber"`
}

type SwapInfo struct {
	IsBuy      bool         `json:"-"`
	LevelsDone int          `json:"-"` // fully consumed levels
	OrdersDone int          `json:"-"` // fully consumed orders in the next level
	PartialRem *uint256.Int `json:"-"` // remaining size of the partially filled order
	ReserveQ   *uint256.Int `json:"-"`
	ReserveB   *uint256.Int `json:"-"`
}

type MarketInfoRPC struct {
	QuoteAsset   common.Address
	BaseAsset    common.Address
	MarketType   *uint256.Int
	HighestBid   *uint256.Int
	LowestAsk    *uint256.Int
	ScaleFactor  *uint256.Int
	TickSize     *uint256.Int
	MaxPrice     *uint256.Int
	MinSize      *uint256.Int
	TakerFee     *uint256.Int
	MakerRebate  *uint256.Int
	ReserveQuote *uint256.Int
	ReserveBase  *uint256.Int
	IsAMMEnabled bool
}

type PriceLevelsRPC struct {
	HighestBid *uint256.Int
	LowestAsk  *uint256.Int
	Bids       []byte
	Asks       []byte
}

type PriceLevelRPC struct {
	Size           *uint256.Int
	LatestNativeId *uint256.Int
	Latest         *uint256.Int
	FillNext       *uint256.Int
}

type OrderRPC struct {
	IsBuy      bool
	Market     common.Address
	Price      *uint256.Int
	Size       *uint256.Int
	OrderType  *uint256.Int
	UserId     *uint256.Int
	FillBefore *uint256.Int
	FillAfter  *uint256.Int
}

type Metadata struct {
	Offset  int              `json:"offset"`
	Pending []common.Address `json:"pending,omitempty"` // launchpad markets not yet graduated
}
