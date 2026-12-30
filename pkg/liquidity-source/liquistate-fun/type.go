package liquistatefun

import (
	"github.com/holiman/uint256"
)

type Gas struct {
	Buy  int64
	Sell int64
	// Graduation is what the buy that graduates the curve pays on top of a plain buy.
	Graduation int64
}

// StaticExtra is what never changes for a curve: every field is an immutable on BondingCurve.
type StaticExtra struct {
	Coin         string       `json:"coin"`
	LaunchedAt   uint64       `json:"launchedAt"`
	VirtualQuote *uint256.Int `json:"virtualQuote"`
	LaunchSupply *uint256.Int `json:"launchSupply"`
	GradMcapUsd  *uint256.Int `json:"gradMcapUsd"`
}

// Extra is the curve state that moves: reserves with every trade, the fee rate when the creator
// lowers it, and the oracle's ETH price, which decides when a buy graduates the curve.
type Extra struct {
	RealQuote    *uint256.Int `json:"realQuote"`
	TokenReserve *uint256.Int `json:"tokenReserve"`
	FeeBps       uint64       `json:"feeBps"`
	Graduated    bool         `json:"graduated"`
	// PriceUsd is oracle.priceUsd(ETH) (18 decimals). Zero when the oracle reverted: a buy calls
	// it after the trade and reverts with it, a sell does not read it.
	PriceUsd *uint256.Int `json:"priceUsd"`
}

// SwapInfo is what CalcAmountOut hands UpdateBalance, and what aggregator-encoding reads to build
// the call. The adapter's data is abi.encode(curve) only: it picks buy or sell from tokenIn.
type SwapInfo struct {
	IsBuy bool   `json:"isBuy"`
	Curve string `json:"curve"`

	NewRealQuote    *uint256.Int `json:"-"`
	NewTokenReserve *uint256.Int `json:"-"`
	// NewGraduated is set when the buy lifts the market cap to the graduation target: the curve
	// graduates inside that buy, and nothing trades on it afterwards.
	NewGraduated bool `json:"-"`
}

// PoolMeta is exposed to encoding so it can build the executor calldata, which is abi.encode(curve).
type PoolMeta struct {
	Curve           string `json:"curve"`
	ApprovalAddress string `json:"approvalAddress"`
	IsBuy           bool   `json:"isBuy"`
	BlockNumber     uint64 `json:"blockNumber"`
}

// ListerMetadata is the lister's cursor into factory.allCoins.
type ListerMetadata struct {
	Offset int `json:"offset"`
}
