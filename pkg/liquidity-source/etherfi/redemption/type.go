package redemption

import "github.com/holiman/uint256"

// Output is the manager's redemption config of one output token.
type Output struct {
	// Bucket is the rate limit consumable at the snapshot block, in units of 1e12 wei.
	Bucket       uint64 `json:"bucket"`
	FeeBps       uint64 `json:"feeBps"`
	SplitBps     uint64 `json:"splitBps"` // share of the fee sent to the treasury
	WatermarkBps uint64 `json:"watermarkBps"`
}

// Extra is one block's snapshot of everything a redemption reads. All fields are values, so a
// copy of the struct is a deep copy.
type Extra struct {
	TotalPooledEther uint256.Int `json:"totalPooledEther"` // LiquidityPool
	TotalValueInLp   uint256.Int `json:"totalValueInLp"`   // the ETH the pool can pay out
	TotalShares      uint256.Int `json:"totalShares"`      // eETH

	// Lido: the share rate is internal ether over internal shares.
	StETHInternalEther  uint256.Int `json:"stEthInternalEther"`
	StETHInternalShares uint256.Int `json:"stEthInternalShares"`
	RestakerStETHShares uint256.Int `json:"restakerStEthShares"`

	BurnLimit uint64    `json:"burnLimit"` // eETH burn bucket, gwei
	Outputs   [2]Output `json:"outputs"`   // ETH, stETH

	// Pauses, each a flag and a PausableUntil timestamp. Manager and eETH stop every swap,
	// LiquidityPool stops ETH out, restaker and Lido stop stETH out, weETH stops weETH in.
	Paused        bool   `json:"paused"`
	PausedUntil   uint64 `json:"pausedUntil"`
	LPPaused      bool   `json:"lpPaused"`
	LPPausedUntil uint64 `json:"lpPausedUntil"`
	StETHPaused   bool   `json:"stEthPaused"`
	StETHUntil    uint64 `json:"stEthPausedUntil"`
	WeETHPaused   bool   `json:"weEthPaused"`
	WeETHUntil    uint64 `json:"weEthPausedUntil"`

	// The stETH/ETH Chainlink check of a stETH redemption.
	PriceAnswer       uint256.Int `json:"priceAnswer"` // 0 when the feed answer is not positive
	PriceUpdatedAt    uint64      `json:"priceUpdatedAt"`
	StalePriceWindow  uint64      `json:"stalePriceWindow"`
	MaxPriceThreshold uint256.Int `json:"maxPriceThreshold"`
}

// SwapInfo is what UpdateState books.
type SwapInfo struct {
	out      int
	amount   uint256.Int // ether value leaving the LiquidityPool
	burned   uint256.Int // eETH shares burned
	bucket   uint64
	burn     uint64
	stShares uint256.Int // stETH shares leaving the restaker
}

type PoolMeta struct {
	BlockNumber     uint64 `json:"blockNumber"`
	ApprovalAddress string `json:"approvalAddress"`
}
