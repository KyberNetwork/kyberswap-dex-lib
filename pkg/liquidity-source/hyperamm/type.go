package hyperamm

import (
	"github.com/holiman/uint256"
)

// StaticExtra holds immutable per-pool data that changes only when a pool is
// redeployed.  It is stored once during pool discovery and never refreshed.
type StaticExtra struct {
	// SwapFeeModule is the per-pool HyperAMMSwapFeeModule contract address.
	SwapFeeModule string `json:"s"`
}

// FeeSample is one point of the tracked fee curve: the fee in bps that
// getSwapFeeInBips returns for a swap of Amount wei of the direction's input token.
type FeeSample struct {
	Amount *uint256.Int `json:"a"`
	FeeBps uint64       `json:"b"`
}

// Extra holds mutable per-pool state that is refreshed by the pool tracker on
// every poll cycle.
type Extra struct {
	// FairPriceFrom is the oracle-derived price (in 1e18 scale) for swapping from token i
	// A value P means: 1 wei of token i in gives P/1e18 wei of token 1-i out before fees.
	FairPriceFrom [2]*uint256.Int `json:"r"`
	// RefFeeFrom is the fee in bps at amount 0 from token i (base fee + standing imbalance
	// component). This simulator reads FeeSamples only; the field stays because routers on the
	// previous version quote with it as their one fee. Never a fallback here: a single fee
	// over-quotes large swaps.
	RefFeeFrom [2]uint64 `json:"f"`
	// FeeSamples is the amount-dependent fee curve per direction, ascending by Amount,
	// starting at 0. The fee grows with size (imbalance penalty + market impact) up to a cap,
	// so a single amount-0 fee over-quotes large swaps by up to ~200 bps.
	FeeSamples [2][]FeeSample `json:"fs,omitempty"`
	// FeeCutFrom is the first amount from which the fee curve is unknown, per direction:
	// a failed fee sample, or stored state that outgrew the sampled grid.
	// The curve is only valid up to its last surviving sample; quotes above that are
	// refused (which includes everything at/above the cut). When the first grid sample
	// failed (curve holds only the amount-0 point), every non-zero quote is refused.
	FeeCutFrom [2]*uint256.Int `json:"fc,omitempty"`
	// IsPaused mirrors the HyperAMM.paused() flag.
	IsPaused bool `json:"p,omitempty"`
}

// MetaInfo is returned by GetMetaInfo and consumed by the transaction builder.
type MetaInfo struct {
	ApprovalAddress string `json:"approvalAddress,omitempty"`
	BlockNumber     uint64 `json:"blockNumber,omitempty"`
	IsZeroToOne     bool   `json:"0,omitempty"`
}

// SwapInfo carries the fee-adjusted input consumed by UpdateBalance.
type SwapInfo struct {
	AmountInAfterFee *uint256.Int `json:"a"`
}
