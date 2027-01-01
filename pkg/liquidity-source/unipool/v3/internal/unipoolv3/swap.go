package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// The swap entry of UniPoolPairSwap: swapWithHint, its pause check and _swap. The commit _swap calls
// (_applyFeesAndResidual and below) is commit.go's.
//
// Not modelled, since none of it changes a number: the recipient check, the callback, the events and their transient
// marks, and the reentrancy guard. The tokens move exactly the amounts the pair transfers.

// SwapResult is what one simulated swap returns.
type SwapResult struct {
	// AmountOut is the output delivered: swapWithHint's return value.
	AmountOut uint256.Int
	// KStar is how many in-path walls the swap filled, swapWithHint's best hint.
	KStar uint16
	// Fee is the whole fee taken on the input: the LPs', the makers' and the protocol's.
	Fee uint256.Int
	// Post is the state after the swap, in the same transaction.
	Post State
	// Work is what the swap ran, for gas estimates.
	Work Work
	// HintWork is, when HintCounted, the Work of the same swap sent with the hint KStar: SwapExactInCounted's.
	HintWork    Work
	HintCounted bool
}

// Work counts the steps a swap ran whose gas varies between swaps.
type Work struct {
	TickLiquidations uint32      // loan ticks liquidated
	Accruals         uint32      // sides whose interest accrued to lent orders
	InterestCuts     uint32      // of their accruals, those that booked a protocol cut of the interest
	NewPotCuts       uint32      // of those, the ones onto a side whose fee pot and booked cut were both zero
	FeeSyncs         uint32      // marks of the fee pots for the FeeSync event, which the pair emits once if any
	Projections      uint32      // sides a liquidation plan projected from the accrued state
	CurveReads       uint32      // reads of the curve parameters
	SpotReads        uint32      // reads of the committed spot
	DynamicFees      uint32      // fee rates resolved on the curve
	Collected        uint32      // walls the sweep collected from the grid edge
	Plans            uint32      // walls split from the curve
	Boundaries       uint32      // searches of the boundary between them
	Fills            uint32      // wall fills
	FreshFills       uint32      // fills of a FRESH slot
	CurveSteps       curve.Steps // iterations of the curve solves
	Flips            uint32      // fills booked again on the other grid
	NewSlotFlips     uint32      // of them, those booked onto a slot unwritten at its version
	// Walls are the walls the swap wrote, each once: the ticks it filled on the OUT grid and those its fills flipped
	// onto the other grid. A later swap of the transaction finds their storage warm.
	Walls []Wall
}

// Wall is a tick of an exec grid: Grid is the Exec index.
type Wall struct {
	Grid uint8
	Tick int32
}

// wrote records that the swap wrote the wall at tick of grid, once.
func (w *Work) wrote(grid uint8, tick int32) {
	for _, v := range w.Walls {
		if v.Grid == grid && v.Tick == tick {
			return
		}
	}
	w.Walls = append(w.Walls, Wall{Grid: grid, Tick: tick})
}

// pauseSwap is UniPoolPairConstants.PAUSE_SWAP, the swap entries' pausedMask bit.
const pauseSwap uint64 = 1 << 0

// SwapExactIn simulates swapWithHint({amountIn, 0, isToken0Out, …}, 0) on st in a block at timestamp now, exactly as
// the deployed pair executes it. amountIn is a uint128 and now at least st.ReadAt.Timestamp. The hint only moves where
// the pair's search starts: any other one gives the same result.
//
// It never writes st: the result's Post is the state after the swap. On a swap the pair refuses, the error is the
// *revert.Error the pair reverts with; revert.ErrInternal wraps a defect of the port, never a refusal of the pair.
func SwapExactIn(st *State, isToken0Out bool, amountIn *uint256.Int, now uint64) (*SwapResult, error) {
	res, _, err := swapWithHint(st, isToken0Out, amountIn, now, 0, 0)
	return res, err
}

// SwapExactInHint is SwapExactIn with swapWithHint's hint kStar: the same result, and the Work of the path the pair
// takes with that hint (its split plan skips the reach check and starts its boundary search at kStar).
func SwapExactInHint(st *State, isToken0Out bool, amountIn *uint256.Int, now uint64, kStar uint16) (*SwapResult,
	error) {
	res, _, err := swapWithHint(st, isToken0Out, amountIn, now, kStar, 0)
	return res, err
}

// SwapExactInCounted is SwapExactIn that also counts, when the swap fills at least minHint walls, the Work of the same
// swap sent with the hint KStar into HintWork: the work of the path the pair takes when a route sends that hint. The
// unhinted swap counts the hinted split plan on copies (hint.go); when that plan finds another split, a hinted swap is
// run. When the hinted path reverts, or returns another output, HintCounted is false: that hint is not to be sent. The
// result is SwapExactIn's in every other field.
func SwapExactInCounted(st *State, isToken0Out bool, amountIn *uint256.Int, now uint64, minHint uint16) (*SwapResult,
	error) {
	res, hinted, err := swapWithHint(st, isToken0Out, amountIn, now, 0, max(minHint, 1))
	if err != nil {
		return nil, err
	}
	switch hinted.status {
	case hintCounted:
		res.HintWork, res.HintCounted = res.Work, true
		res.HintWork.swapPlan(&hinted)
	case hintOtherBoundary, hintSplitDiffers:
		if h, err := SwapExactInHint(st, isToken0Out, amountIn, now, res.KStar); err == nil &&
			h.AmountOut.Eq(&res.AmountOut) {
			res.HintWork, res.HintCounted = h.Work, true
		}
	}
	return res, nil
}

// swapWithHint runs the swap with the hint kStar and, when countHint is not zero, counts the hinted plan of a swap
// filling at least countHint walls (hint.go).
//
// port of UniPoolPairSwap.swapWithHint.
func swapWithHint(st *State, isToken0Out bool, amountIn *uint256.Int, now uint64, kStar, countHint uint16) (
	_ *SwapResult, hinted hintCount, err error) {
	defer revert.Recover(&err)
	res := &SwapResult{Post: *st} // shares st's slices until it writes one
	post := &res.Post
	// _swap(params, maxFillTicks, uint256(kStar) + 1)
	x := &call{s: post, now: now, work: &res.Work, planHint: uint64(kStar) + 1, countHint: uint64(countHint)}
	// Utils._requireNotPaused(Constants.PAUSE_SWAP)
	if post.Pair.PausedMask&pauseSwap != 0 {
		revert.Throw(&revert.Error{Name: "UniPoolPairPaused", Args: []uint256.Int{word(pauseSwap)}})
	}
	x.swap(isToken0Out, amountIn, res)
	post.Exec[0].owned, post.Exec[1].owned = false, false
	post.ReadAt.Timestamp = now
	return res, x.hinted, nil
}

// swap runs one exact-in swap on x's state: the zero-input check, the preamble and its parked fence, the whole-input
// fee resolved once, the wall sweep and curve residual on the net budget, the output check, the commit and the two balance
// moves.
//
// port of UniPoolPairSwap._swap.
func (x *call) swap(isToken0Out bool, amountIn *uint256.Int, res *SwapResult) {
	// require(params.amountIn > 0, IUniPoolPairCore.UniPoolPairInvalidAmount())
	if amountIn.IsZero() {
		revert.Throw(revert.ErrUniPoolPairInvalidAmount)
	}
	// settle the liquidation backlog first; parked fence on the OUT side only
	x.stabilizeEntryFencedOut(isToken0Out)
	out, in := sides(isToken0Out)

	// uint24 totalSwapFeePips = Fees.swapFeePips(s, params.isToken0Out, params.amountIn)
	totalSwapFeePips := x.swapFeePips(isToken0Out, amountIn)
	// uint256 net = uint256(params.amountIn) * (PIPS - totalSwapFeePips) / PIPS
	rate := word(uint64(totalSwapFeePips))
	keep := fp.Sub(fp.PIPS, &rate)
	net := fp.Mul(amountIn, &keep)
	net = fp.Div(&net, fp.PIPS)
	res.Fee = fp.Sub(amountIn, &net)
	sw := x.sweep(isToken0Out, &net)

	// amountOut_ = sw.takerOut.toUint128(); require(amountOut_ > 0, UniPoolPairInsufficientOutput())
	res.AmountOut = fp.ToUint128(&sw.TakerOut)
	if res.AmountOut.IsZero() {
		revert.Throw(revert.ErrUniPoolPairInsufficientOutput)
	}

	x.applyFeesAndResidual(isToken0Out, amountIn, &net, &sw)

	// the output leaves the pair, whose balance can be below what its ledger holds (an issuer can destroy tokens), and the
	// input reaches it
	if x.s.Token[out].BalanceOf.Lt(&res.AmountOut) {
		revert.Throw(revert.ErrOutputNotHeld)
	}
	x.s.Token[out].BalanceOf.Sub(&x.s.Token[out].BalanceOf, &res.AmountOut)
	x.s.Token[in].BalanceOf.Add(&x.s.Token[in].BalanceOf, amountIn)

	emitSwap(&sw)
	// the plan counts in-path walls filled, at most maxFillTicks (a uint16): the cast keeps it whole
	res.KStar = uint16(sw.Plan)
}

// emitSwap is the Swap event's two checked expressions, in their order: the maker fee's cast, then wallOut's
// subtraction. The event is not modelled.
//
// port of UniPoolPairSwap._emitSwap.
func emitSwap(sw *sweepResult) {
	// d.makerFee = sw.makerFeeReserved.toUint128()
	fp.ToUint128(&sw.MakerFeeReserved)
	// d.wallOut = sw.takerOut - sw.residualOut
	fp.Sub(&sw.TakerOut, &sw.ResidualOut)
}
