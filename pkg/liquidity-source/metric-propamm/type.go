package metricpropamm

import (
	"math/big"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
)

type PairData struct {
	Bid                  string `json:"bidAdj"`
	Ask                  string `json:"askAdj"`
	QuoteAvailable       bool   `json:"quoteAvailable"`
	TotalToken0Available string `json:"totalToken0Available"`
	TotalToken1Available string `json:"totalToken1Available"`
	QuoteExpiration      int64  `json:"quoteExpiration"`
	Depth                Depth  `json:"depth"`
}

type Depth struct {
	Asks []PairBin `json:"asks"`
	Bids []PairBin `json:"bids"`
}

type PairBin struct {
	BinIdx           int64  `json:"binIdx"`
	Price            string `json:"price"`
	CummlativeVolume string `json:"cumulativeVolume"`
	CumulativeInput  string `json:"cumulativeInputVolume"`
	PriceImpactE6    string `json:"priceImpactE6"`
}

type StaticExtra struct {
	Pair                 string `json:"pair"`
	PriceProviderAddress string `json:"priceProvider"`

	SwapWhitelistingEnabled bool `json:"swapWhitelisting,omitempty"`
}

type Extra struct {
	InitBid *uint256.Int `json:"initBid"`
	InitAsk *uint256.Int `json:"initAsk"`

	QuoteAvailable bool  `json:"qA"`
	MaxAge         int64 `json:"maxAge"`

	IsV2 bool `json:"isV2"`

	// Extensions is the number of pool extensions (metric-propamm), each adding swap gas.
	Extensions int `json:"ext,omitempty"`

	Asks []Bin `json:"asks"`
	Bids []Bin `json:"bids"`
}

type Bin struct {
	BinIdx           int64        `json:"bi"`
	Price            *uint256.Int `json:"p"`
	CumulativeVolume *uint256.Int `json:"cv"` // total amountOut that can be swapped up to this bin (inclusive)
	// CumulativeInput is the total amountIn paid through this bin. Nil in pools stored before it was tracked.
	CumulativeInput *uint256.Int `json:"ci,omitempty"`
}

type PoolMeta struct {
	SwapDirection        bool   `json:"swapDir"`
	PriceProviderAddress string `json:"priceProvider"`
	BlockNumber          uint64 `json:"blockNumber"`
}

// Stored amounts are bare JSON numbers, which uint256 reads but writes quoted; the two MarshalJSON keep them bare.

func (e Extra) MarshalJSON() ([]byte, error) {
	type plain Extra
	return json.Marshal(struct {
		InitBid *big.Int `json:"initBid"`
		InitAsk *big.Int `json:"initAsk"`
		plain
	}{e.InitBid.ToBig(), e.InitAsk.ToBig(), plain(e)})
}

func (b Bin) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		BinIdx           int64    `json:"bi"`
		Price            *big.Int `json:"p"`
		CumulativeVolume *big.Int `json:"cv"`
		CumulativeInput  *big.Int `json:"ci,omitempty"`
	}{b.BinIdx, b.Price.ToBig(), b.CumulativeVolume.ToBig(), b.CumulativeInput.ToBig()})
}
