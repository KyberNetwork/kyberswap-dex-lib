package nativeob

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/holiman/uint256"
)

// Order is one resting pool order, or one sub-order of a batch slot when Maker is set.
type Order struct {
	Pos   uint32          `json:"p,omitempty"`
	Maker *common.Address `json:"m,omitempty"`
	Slot  uint16          `json:"s,omitempty"`
	Sub   uint8           `json:"i,omitempty"`
	Tick  uint32          `json:"t"`
	Q     uint8           `json:"q,omitempty"`
	Units uint32          `json:"u"` // open amount is Units * 10^Q base wei
}

type Extra struct {
	Config *uint256.Int `json:"c,omitempty"` // the market's current config word C
	// Orders a taker fills, best first, by token in: [0] bids (sell base), [1] asks (buy base).
	Orders [2][]Order `json:"o"`
	// Synced is the block up to which the core's logs are decoded into Orders and Idle, for good.
	Synced uint64 `json:"b,omitempty"`
	// Idle are the known orders outside Orders: all of them while the logs are behind, so nothing is quoted from a
	// partial book, then those found gone, until Synced passes the block they were found gone at.
	Idle []IdleOrder `json:"k,omitempty"`
}

// IdleOrder is a pool position, or a batch slot when Maker is set.
type IdleOrder struct {
	Pos   uint32          `json:"p,omitempty"`
	Maker *common.Address `json:"m,omitempty"`
	Slot  uint16          `json:"s,omitempty"`
	Gone  uint64          `json:"g,omitempty"` // block it was first read empty at, 0 while it holds an order
}

type StaticExtra struct {
	MarketID uint32 `json:"m"`
	Core     string `json:"c"`
	Router   string `json:"r"`
}

// SwapInfo is what the encoder needs for OloRouter.swap(c, take, amounts, dest, list).
type SwapInfo struct {
	Router string        `json:"r"`
	Config *uint256.Int  `json:"c"`
	Buy    bool          `json:"b"` // take bit 0; a buy is also in quote mode
	List   hexutil.Bytes `json:"l"`

	fills []fill
}

type fill struct {
	idx   int
	units uint32
}

type Metadata struct {
	Offset uint32 `json:"offset"`
}
