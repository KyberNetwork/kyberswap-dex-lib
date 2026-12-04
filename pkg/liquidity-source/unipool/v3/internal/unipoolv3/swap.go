package unipoolv3

import (
	"github.com/holiman/uint256"

	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// The swap entry of UniPoolPairSwap: swapWithHint, its pause check, _swap and the SwapFlowData of _emitSwap. The commit
// _swap calls (_applyFeesAndResidual and below) is commit.go's.
//
// Not modelled, since none of it changes a number: the recipient check, the callback, the events and their transient
// marks, and the reentrancy guard. The tokens move exactly the amounts the pair transfers.

// SwapResult is what one simulated swap returns.
type SwapResult struct {
	// AmountOut is the output delivered: swapWithHint's return value.
	AmountOut uint256.Int
	// KStar is how many in-path walls the swap filled, swapWithHint's best hint.
	KStar uint16
	// Flow is the Swap event's SwapFlowData, each leg of the output and of the fee.
	Flow SwapFlow
	// Post is the state after the swap, in the same transaction.
	Post State
	// Work is what the swap ran, for gas estimates.
	Work Work
}

// Work counts the steps a swap ran whose gas varies between swaps.
type Work struct {
	TickLiquidations uint32 // loan ticks liquidated
	Accruals         uint32 // sides whose interest accrued to lent orders
	CurveReads       uint32 // reads of the curve parameters
	SpotReads        uint32 // reads of the committed spot
	Plans            uint32 // walls split from the curve
	Boundaries       uint32 // searches of the boundary between them
	Fills            uint32 // wall fills
	RepegTries       uint32 // repeg steps solved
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

// pauseSwap is UniPoolPairConstants.PAUSE_SWAP, the swap entries' pausedMask bit.
const pauseSwap uint64 = 1 << 0

// SwapExactIn simulates swapWithHint({amountIn, 0, isToken0Out, …}, 0) on st in a block at timestamp now, exactly as
// the deployed pair executes it. amountIn is a uint128 and now at least st.ReadAt.Timestamp. The hint only moves where
// the pair's search starts: any other one gives the same result.
//
// It never writes st: the result's Post is the state after the swap. On a swap the pair refuses, the error is the
// *revert.Error the pair reverts with; revert.ErrInternal wraps a defect of the port, never a refusal of the pair.
func SwapExactIn(st *State, isToken0Out bool, amountIn *uint256.Int, now uint64) (_ *SwapResult, err error) {
	defer revert.Recover(&err)
	res := &SwapResult{Post: *st} // shares st's slices until it writes one
	post := &res.Post
	x := &call{s: post, now: now, work: &res.Work}
	// Utils._requireNotPaused(Constants.PAUSE_SWAP)
	if post.Pair.PausedMask&pauseSwap != 0 {
		revert.Throw(&revert.Error{Name: "UniPoolPairPaused", Args: []uint256.Int{word(pauseSwap)}})
	}
	x.swap(isToken0Out, amountIn, res)
	for side := range 2 {
		post.Exec[side].owned, post.Loans[side].owned = false, false
	}
	post.ReadAt.Timestamp = now
	return res, nil
}

// swap runs one exact-in swap on x's state: the zero-input check, the preamble and its parked fence, the whole-input
// fee resolved once, the wall sweep and curve residual on the net budget, the output check, the commit, the two balance
// moves and the Swap event's flow.
//
// port of UniPoolPairSwap._swap.
func (x *call) swap(isToken0Out bool, amountIn *uint256.Int, res *SwapResult) {
	// require(params.amountIn > 0, IUniPoolPairCore.UniPoolPairInvalidAmount())
	if amountIn.IsZero() {
		revert.Throw(revert.ErrUniPoolPairInvalidAmount)
	}
	// settle the liquidation backlog first; parked fence on the OUT side only
	x.stabilizeEntryFencedOut(isToken0Out)
	out, in := sideOf(isToken0Out), sideOf(!isToken0Out)

	// uint24 totalSwapFeePips = Fees.swapFeePips(s, params.isToken0Out, params.amountIn)
	totalSwapFeePips := x.swapFeePips(isToken0Out, amountIn)
	// uint256 net = uint256(params.amountIn) * (PIPS - totalSwapFeePips) / PIPS
	rate := word(uint64(totalSwapFeePips))
	keep := fp.Sub(fp.PIPS, &rate)
	net := fp.Mul(amountIn, &keep)
	net = fp.Div(&net, fp.PIPS)
	// Sweep.sweep(s, params.isToken0Out, net, params.isToken0Out ? 0 : type(uint256).max, maxFillTicks,
	// s.lpSwapFeePips, planHint)
	boundPrice := zero
	if !isToken0Out {
		boundPrice = maxUint256
	}
	sw := x.sweep(isToken0Out, &net, &boundPrice, uint64(x.s.Pair.MaxFillTicks), x.s.Pair.LpSwapFeePips)

	// amountOut_ = sw.takerOut.toUint128(); require(amountOut_ > 0, UniPoolPairInsufficientOutput())
	res.AmountOut = fp.ToUint128(&sw.TakerOut)
	if res.AmountOut.IsZero() {
		revert.Throw(revert.ErrUniPoolPairInsufficientOutput)
	}

	lpFee, protocolFee := x.applyFeesAndResidual(isToken0Out, amountIn, totalSwapFeePips, &sw)

	// the output leaves the pair, whose balance can be below what its ledger holds (an issuer can destroy tokens), and the
	// input reaches it
	if x.s.Token[out].BalanceOf.Lt(&res.AmountOut) {
		revert.Throw(revert.ErrOutputNotHeld)
	}
	x.s.Token[out].BalanceOf.Sub(&x.s.Token[out].BalanceOf, &res.AmountOut)
	x.s.Token[in].BalanceOf.Add(&x.s.Token[in].BalanceOf, amountIn)

	res.Flow = emitSwap(totalSwapFeePips, &lpFee, &protocolFee, &sw)
	// the plan counts in-path walls filled, at most maxFillTicks (a uint16): the cast keeps it whole
	res.KStar = uint16(sw.Plan)
}

// emitSwap is the Swap event's SwapFlowData: the fee legs and the wall/curve split of the output. The event is not
// modelled; its two checked expressions are, in their order (the maker fee's cast, then wallOut's subtraction).
// isToken0Out, amountIn and amountOut, its other fields, are the request's and the result's own.
//
// port of UniPoolPairSwap._emitSwap.
func emitSwap(totalSwapFeePips uint32, lpFee, protocolFee *uint256.Int, sw *sweepResult) SwapFlow {
	var d SwapFlow
	d.TotalSwapFeePips = totalSwapFeePips
	d.LpFee = *lpFee
	// d.makerFee = sw.makerFeeReserved.toUint128()
	d.MakerFee = fp.ToUint128(&sw.MakerFeeReserved)
	d.ProtocolFee = *protocolFee
	// d.wallOut = sw.takerOut - sw.residualOut
	d.WallOut = fp.Sub(&sw.TakerOut, &sw.ResidualOut)
	d.ResidualNetIn = sw.ResidualNetIn
	d.ResidualOut = sw.ResidualOut
	return d
}
