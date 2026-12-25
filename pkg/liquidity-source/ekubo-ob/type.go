package ekuboob

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// Level is a persisted resting price level in Extra.
// Asks (selling token0 for token1) are stored in strictly increasing level order; Depth is in token0.
// Bids (selling token1 for token0) are stored in strictly decreasing level order; Depth is in token1.
type Level struct {
	Level int32        `json:"l"`
	Depth *uint256.Int `json:"d"`
}

// BookLevel is the precomputed in-memory representation used by PoolSimulator.
// PriceX128 is levelToPriceX128(level) for asks and levelToPriceX128(-level) for bids,
// i.e. the Q128.128 price of the makers' sell token denominated in their buy token.
type BookLevel struct {
	Level     int32
	PriceX128 uint256.Int
	Depth     uint256.Int
}

// StaticExtra holds immutable per-book contract and token metadata.
// Token0 and Token1 are the raw on-chain sorted book addresses (0x0000...0000 for native currency),
// while entity.Pool.Tokens holds the wrapped-native lowercase addresses per KyberSwap convention.
type StaticExtra struct {
	Core        string `json:"core"`
	LimitOrders string `json:"limitOrders"`
	DataFetcher string `json:"dataFetcher"`
	Router      string `json:"router"`
	Token0      string `json:"token0"`
	Token1      string `json:"token1"`
	MaxAgeSec   int64  `json:"maxAgeSec,omitempty"`
}

// Extra holds the mutable tracked book depth snapshot.
type Extra struct {
	ResetDue      uint64  `json:"resetDue,omitempty"`
	Tracked       bool    `json:"tracked"`
	Asks          []Level `json:"asks,omitempty"`
	Bids          []Level `json:"bids,omitempty"`
	AsksTruncated bool    `json:"asksTruncated,omitempty"`
	BidsTruncated bool    `json:"bidsTruncated,omitempty"`
}

// PoolMeta is returned by PoolSimulator.GetMetaInfo for route encoding and block-number propagation.
type PoolMeta struct {
	pool.ApprovalInfo                // the router, which pulls the input
	Core              common.Address `json:"core"`
	LimitOrders       common.Address `json:"limitOrders"`
	Router            common.Address `json:"router"`
	Token0            common.Address `json:"token0"`
	Token1            common.Address `json:"token1"`
	IsToken1          bool           `json:"isToken1"`
	BlockNumber       uint64         `json:"blockNumber"`
}

// SwapInfo carries both the execution parameters required to build an Ekubo YulRouter v0.9.0
// LimitOrdersHop (hop type 0x03) or a direct Core.forward(limitOrders, ...) TakeParameters payload,
// and the internal post-swap cursor consumed by PoolSimulator.UpdateState. Its amounts are pointers because
// a uint256.Int held by value encodes to JSON as an array that cannot be decoded.
type SwapInfo struct {
	Forwardee      common.Address `json:"forwardee"`
	Token0         common.Address `json:"token0"`
	Token1         common.Address `json:"token1"`
	IsToken1       bool           `json:"isToken1"`
	IsExactOut     bool           `json:"isExactOut,omitempty"`
	StartLevel     int32          `json:"startLevel"`
	LimitLevel     int32          `json:"limitLevel"`
	AllowPartial   bool           `json:"allowPartial,omitempty"`
	ConsumeAll     bool           `json:"consumeAll"`
	ConsumedAmount *uint256.Int   `json:"consumedAmount"`
	NetCostAmount  *uint256.Int   `json:"netCostAmount"`

	bookSideIsToken1 bool
	nextIndex        int
	nextSpent        uint256.Int
	filledOut        uint256.Int
}
