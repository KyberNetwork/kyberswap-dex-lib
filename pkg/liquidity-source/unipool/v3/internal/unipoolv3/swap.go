package unipoolv3

import (
	"errors"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// Entry is the pair entry point a swap goes through. All three run the same _swap and
// book the same result; they differ in the tick-fill cap and in where the boundary search starts.
type Entry uint8

const (
	// EntrySwapWithHint is swapWithHint(SwapParams, uint16 kStar): the cap is
	// maxFillTicks, the search starts at KStar (0 is the unhinted search), and it returns amountOut.
	EntrySwapWithHint Entry = iota
	// EntrySwap is swap(SwapParams): unhinted, the cap is maxFillTicks.
	EntrySwap
	// EntrySwapCapped is swap(SwapParams, uint16 maxFillTicks): unhinted, the cap is
	// MaxFillTicks clamped to [minFillTicks, maxFillTicks].
	EntrySwapCapped
)

// SwapRequest is one exact-in swap: SwapParams plus the entry point and the block it is mined in. The recipient
// and the callback data of SwapParams change no number the pair computes (the recipient only has to be nonzero),
// so they are not modelled.
type SwapRequest struct {
	// IsToken0Out is SwapParams.isToken0Out: token0 is the output, token1 the input.
	IsToken0Out bool
	// AmountIn is SwapParams.amountIn, the gross input (a uint128 on chain; a larger one is ErrAmountTooLarge).
	AmountIn uint256.Int
	// AmountOutMin is SwapParams.amountOut, the caller's floor on the output (uint128); 0 asks for none beyond
	// the pair's own nonzero-output check.
	AmountOutMin uint256.Int
	// Entry is the entry point.
	Entry Entry
	// KStar is swapWithHint's hint (EntrySwapWithHint only). It moves where the boundary search starts, never
	// what the swap books; it changes only the gas.
	KStar uint16
	// MaxFillTicks is the requested cap of EntrySwapCapped.
	MaxFillTicks uint16
	// Timestamp is block.timestamp of the transaction the swap runs in. It must not precede the state's
	// lastUpdateTimestamp (the chain never runs a block earlier than one it already ran).
	Timestamp uint64
	// BlockNumber is block.number of that transaction; it becomes the post-state's ReadAt.Number.
	BlockNumber uint64
}

// SwapResult is what one simulated swap returns. Every field is a copy: none aliases the input state.
type SwapResult struct {
	// AmountOut is the output delivered: swapWithHint's return value.
	AmountOut uint256.Int
	// KStar is Sweep.SweepResult.plan: the in-path walls the swap filled, the hint for swapWithHint.
	KStar uint16
	// Flow is the Swap event's SwapFlowData, each leg of the output and of the fee.
	Flow SwapFlow
	// Counters are the work the swap did, the inputs of a gas model.
	Counters Counters
	// Post is the state after the swap, in the same transaction (its Tx scratch is the swap's).
	Post State
}

// SwapFlow is UniPoolTypes.SwapFlowData as the Swap event carries it.
type SwapFlow struct {
	TotalSwapFeePips uint32 // uint24
	LpFee            uint256.Int
	MakerFee         uint256.Int
	ProtocolFee      uint256.Int
	WallOut          uint256.Int
	ResidualNetIn    uint256.Int
	ResidualOut      uint256.Int
}

// Counters count the work a swap did, for the gas model. They never decide a number.
type Counters struct {
	AccrualRan        bool      // updateState ran past its same-block fast path
	LiquidatedTicks   [2]uint32 // ticks the preamble settled per side
	LiquidationPasses uint32    // passes of liquidateUntilStable
	TicksCollected    uint32    // order-bearing ticks _collectCrossedTicks returned
	StaleFills        uint32    // walls filled at or past the spot
	SubBucketFills    uint32    // sub-buckets a fill touched
	SlotsClosed       uint32    // sub-buckets consumed whole (version bumped)
	Flips             uint32    // flipOnFill bookings
	Rescales          uint32    // rescaleBucket calls
	PlanProbes        uint32    // deciding probes of the split plan
	DSolves           uint32    // Newton solves of D, cold or warm
	YSolves           uint32    // Newton solves of y
	Reconstructions   uint32    // EffectiveState reconstructions
	CurveLeg          bool      // a residual priced on the curve
	RepegCommitted    bool      // tweakPrice committed a new priceScale
	AnchorAdvanced    bool      // the consumed band anchor moved to walkEnd
}

// ErrAmountTooLarge refuses an input or a floor past uint128: SwapParams cannot encode it, so no call exists to
// simulate. Not a contract error.
var ErrAmountTooLarge = errors.New("unipoolv3: amount does not fit SwapParams' uint128")

// errNotPorted is the answer while the swap's commit is not ported.
var errNotPorted = errors.New("unipoolv3: swap path not ported yet")

// SwapExactIn is the entry of the swap simulation. Today it simulates nothing: the swap's commit (shares, repeg,
// oracle, spread guard) and the anchor walk are not ported, so it refuses every swap, with ErrAmountTooLarge for an
// input or a floor SwapParams cannot encode and with errNotPorted ("swap path not ported yet") for any other.
//
// Once they are ported, it simulates req on st exactly as the pinned pair executes it: the preamble (accrual,
// liquidations, parked fence), the whole-input fee, the wall sweep and the curve residual, the commit and the anchor
// walk. It never mutates st; the result's Post is the state after the swap. On a swap the pair refuses, the error is
// the *revert.Error the pair reverts with (errors.Is against the revert.Err* sentinels); revert.ErrInternal wraps a
// defect of the port, never a refusal of the pair.
func SwapExactIn(st *State, req SwapRequest) (res SwapResult, err error) {
	defer revert.Recover(&err)
	if req.AmountIn.BitLen() > 128 || req.AmountOutMin.BitLen() > 128 {
		return SwapResult{}, ErrAmountTooLarge
	}
	return SwapResult{}, errNotPorted
}
