package velodromev1

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	uniswapv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v2"
)

type PoolStaticExtra struct {
	FeePrecision uint64 `json:"feePrecision"`
	Stable       bool   `json:"stable,omitempty"`
	Gas          int64  `json:"g,omitempty"`
}

type PoolExtra struct {
	IsPaused bool   `json:"isPaused,omitempty"`
	Fee      uint64 `json:"fee"`
	// FeeKept is the percentage of the fee that stays in the pair's reserves, see PoolTracker.feeKept.
	FeeKept uint8 `json:"fK,omitempty"`

	// Balance0 and Balance1 are balanceOf(pair) of the pool tokens, read at the block of the reserves. They differ
	// from the reserves when the pair was donated to (above) or lost tokens (below). Both nil (an extra saved before
	// these fields existed, or a balanceOf that failed) means unknown: the swap is then not checked against them.
	Balance0 *uint256.Int `json:"balance0,omitempty"`
	Balance1 *uint256.Int `json:"balance1,omitempty"`
}

type PoolMeta struct {
	Fee             uint64 `json:"f"`
	FeePrecision    uint64 `json:"p"`
	Stable          bool   `json:"s,omitempty"`
	ApprovalAddress string `json:"approvalAddress"`
	BlockNumber     uint64 `json:"blockNumber"`
}

// FeeSwapInfo is what CalcAmtOut/CalcAmtIn hand to UpdateState when the balances are unknown: the part of the fee
// that leaves the pair.
type FeeSwapInfo struct {
	Fee uint256.Int `json:"-"`
}

// SwapInfo is what CalcAmtOut/CalcAmtIn hand to UpdateState when the balances of the pair are known: the
// balances after the swap, which the pair stores as its new reserves, indexed as the pool tokens. UpdateState
// applies them as they are and does not run the swap again. The fields are internal state, so they are not part of
// the swap extra in the route response.
type SwapInfo struct {
	NewBalance0 uint256.Int `json:"-"`
	NewBalance1 uint256.Int `json:"-"`
	fee         uint256.Int
}

type PairMetadata struct {
	Dec0 *uint256.Int
	Dec1 *uint256.Int
	R0   *uint256.Int
	R1   *uint256.Int
	St   bool
	T0   common.Address
	T1   common.Address
	Fee  uint64
}

// gaugeFlag is the storage slot of a pair's hasActiveGauge flag, and its byte counted from the lowest.
type gaugeFlag struct {
	slot    int64
	byteIdx int
}

type ReserveData = uniswapv2.ReserveData

type PairFactoryData struct {
	AllPairsLength int64
	IsPaused       bool
}
