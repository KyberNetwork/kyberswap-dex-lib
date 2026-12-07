package syntropiaprop

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	orderbook "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/order-book"
)

// Extra adds the pair's price expiry (unix seconds, from Pricing.getPairState) to the levels.
type Extra struct {
	orderbook.Extra
	Expiry int64 `json:"e"`
}

type StaticExtra struct {
	Pool string `json:"pool"`
}

// TokenPair is one entry of getPairs(), with token0 < token1.
type TokenPair struct {
	Token0 common.Address
	Token1 common.Address
}

// Level is one probe of the lens: amountIn spent in one swap returns amountOut, in raw units.
type Level struct {
	AmountIn  *big.Int
	AmountOut *big.Int
}

// Book is getOrderbook(base, quote)'s first return value. Asks spend quote for base and bids
// spend base for quote. A side the pool will not fill has no levels.
type Book struct {
	Base                common.Address
	Quote               common.Address
	AskCumulativeLevels []Level
	BidCumulativeLevels []Level
	BalanceBase         *big.Int
	BalanceQuote        *big.Int
}

// The lens has three return values; ethrpc decodes them into one struct.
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
