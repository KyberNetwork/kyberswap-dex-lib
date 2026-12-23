package firstintentprop

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

// StaticExtra is what a pair fixes at its initialization.
type StaticExtra struct {
	Vault string `json:"vault"`
	// LotSize is token0's smallest units in one lot of a level.
	LotSize *uint256.Int `json:"lotSize"`
	// RouterRegistry is empty for a pair that admits the callers of its own table alone.
	RouterRegistry string       `json:"routerRegistry,omitempty"`
	RouterFeature  *uint256.Int `json:"routerFeature,omitempty"`
}

// Level is a price, as an offset from mid away from the taker, and what is left of it in token0's
// smallest unit.
type Level struct {
	Offset uint64      `json:"o"`
	Size   uint256.Int `json:"s"`
}

// Extra is a pair's state at one block. Arrays of two are indexed by token.
type Extra struct {
	// Mid is the price of one smallest unit of token0 in smallest units of token1, times 1e18.
	Mid       uint256.Int `json:"mid"`
	WrittenAt int64       `json:"writtenAt"`
	TTL       int64       `json:"ttl"`
	// Widen is how far every level moves from mid for each second of age.
	Widen uint64 `json:"widen"`
	// Markup is how far every level moves from mid for the executor.
	Markup uint64 `json:"markup"`
	Live   bool   `json:"live"`
	// Callable is whether the pair admits the executor as a caller.
	Callable bool `json:"callable"`
	// Levels are, by the token paid in, what the pair still takes, best first: its bids for token0,
	// its asks for token1.
	Levels [2][maxLevels]Level `json:"levels"`
	// Room is the most the pair may pay of each token in one swap now.
	Room [2]uint256.Int `json:"room"`
	// Inventory is what the vault holds of each token, for every pair it pays for.
	Inventory [2]uint256.Int `json:"inventory"`
}

// SwapInfo is the index of the token paid in.
type SwapInfo struct {
	In int `json:"in"`
}

// PoolMeta is what the encoder needs: the pair is approved for the exact input, and called with
// swapExactIn(zeroForOne, amountIn, amountOutMin, to, deadline).
type PoolMeta struct {
	BlockNumber     uint64 `json:"blockNumber"`
	ApprovalAddress string `json:"approvalAddress"`
	ZeroForOne      bool   `json:"zeroForOne"`
}

type rpcLevel struct {
	Offset uint16
	Lots   *big.Int
}

type rpcPrice struct {
	Mid       *big.Int
	Version   uint64
	WrittenAt *big.Int
	Ttl       uint8
	Widen     uint16
	Bids      [maxLevels]rpcLevel
	Asks      [maxLevels]rpcLevel
	SeenBid   *big.Int
	SeenAsk   *big.Int
	Live      bool
}

// rpcPriceResult: the ABI decoder writes a single tuple result into the first field.
type rpcPriceResult struct{ Price rpcPrice }

type rpcTaken struct{ Bid, Ask *big.Int }

type rpcCaller struct {
	Allowed bool
	Markup  uint16
}

type rpcFeature struct {
	Previous, Current, Next common.Address
	Paused                  bool
}
