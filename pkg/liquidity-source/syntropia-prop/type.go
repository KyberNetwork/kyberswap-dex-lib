package syntropiaprop

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	orderbook "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/order-book"
)

type Extra struct {
	orderbook.Extra
	Expiry int64 `json:"e"`
	// DecayMax (millionths of the output) is the fee added by the last DecayWindow seconds before
	// Expiry, ramping up linearly. Pools stored without them quote no decay.
	DecayMax    uint16 `json:"dm,omitempty"`
	DecayWindow uint8  `json:"dw,omitempty"`
}

type StaticExtra struct {
	Pool string `json:"pool"`
}

type TokenPair struct {
	Token0 common.Address
	Token1 common.Address
}

type Level struct {
	AmountIn  *big.Int
	AmountOut *big.Int
}

// Book: asks spend quote for base, bids spend base for quote.
type Book struct {
	Base                common.Address
	Quote               common.Address
	AskCumulativeLevels []Level
	BidCumulativeLevels []Level
	BalanceBase         *big.Int
	BalanceQuote        *big.Int
}

type getOrderbookResult struct {
	Book           Book
	BlockNumber    *big.Int
	BlockTimestamp *big.Int
}

type pairState struct {
	PriceX96 *big.Int
	Fee01    uint16
	Fee10    uint16
	Expiry   uint32
}

type rules struct {
	PriorityThreshold uint64
	PriorityPenalty   uint16
	DecayWindow       uint8
	DecayMax          uint16
}

type contracts struct {
	Pricing common.Address
	Vault   common.Address
}

type snapshot struct {
	book        getOrderbookResult
	contracts   contracts
	pairState   pairState
	rules       rules
	available   [2]*big.Int
	blockNumber uint64
	stale       bool
}
