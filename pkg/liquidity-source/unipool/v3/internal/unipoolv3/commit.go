package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// UniPoolPairSwap's commit: the fee split, both reserves, the repeg and the price band's anchor.

// sides is the swap's (out, in) side indices: (token0, token1) for a token0-out swap, else (token1, token0).
func sides(isToken0Out bool) (out, in uint8) {
	if isToken0Out {
		return 0, 1
	}
	return 1, 0
}

// applyFeesAndResidual splits the whole-input fee and commits the sweep's residual: the free-reserve gate on the
// curve leg, the protocol fee to the in side's pot, then _commitInLeg. It returns the retained LP fee and the
// protocol fee (uint128 words).
//
// port of UniPoolPairSwap._applyFeesAndResidual. amountIn is the uint128 swap input and
// totalSwapFeePips the uint24 rate _swap resolved.
func (x *call) applyFeesAndResidual(isToken0Out bool, amountIn *uint256.Int, totalSwapFeePips uint32,
	sw *sweepResult) (lpFee, protocolFee uint256.Int) {
	outSide, inSide := sides(isToken0Out)

	// uint128 residualOut = sw.residualOut.toUint128()
	residualOut := fp.ToUint128(&sw.ResidualOut)
	// require(residualOut == 0 || residualOut < Availability._freeReserve(tokenOut), ...): the free reserve is read
	// only for a curve leg
	if !residualOut.IsZero() {
		free := x.freeReserve(outSide)
		if !residualOut.Lt(&free) {
			revert.Throw(revert.ErrUniPoolPairInsufficientSwapLiquidity)
		}
	}

	// protocolFee_ = amountIn.mulDivUnchecked(s.protocolSwapFeePips, PIPS)
	protocolSwapFeePips := word(uint64(x.s.Pair.ProtocolSwapFeePips))
	protocolFee = fp.MulDivUnchecked(amountIn, &protocolSwapFeePips, fp.PIPS)
	// uint256 net = uint256(amountIn) * (PIPS - totalSwapFeePips) / PIPS
	fee := word(uint64(totalSwapFeePips))
	keep := fp.Sub(fp.PIPS, &fee)
	net := fp.Mul(amountIn, &keep)
	net = fp.Div(&net, fp.PIPS)
	// lpFee_ = (uint256(amountIn) - protocolFee_ - net - sw.makerFeeReserved).toUint128()
	lp := fp.Sub(amountIn, &protocolFee)
	lp = fp.Sub(&lp, &net)
	lp = fp.Sub(&lp, &sw.MakerFeeReserved)
	lpFee = fp.ToUint128(&lp)

	// uint128 reserveInDelta = (sw.residualNetIn + lpFee_).toUint128()
	delta := fp.Add(&sw.ResidualNetIn, &lpFee)
	reserveInDelta := fp.ToUint128(&delta)

	// bool preOk = sw.residualNetIn == 0 && residualOut == 0 && lpFee_ != 0 && Fees.committedPriceable(): the solve
	// runs only for a fee-bearing zero-residual swap, on the reserves before the commit
	preOk := sw.ResidualNetIn.IsZero() && residualOut.IsZero() && !lpFee.IsZero() && x.committedPriceable()

	// the fee pot moves only by a nonzero fee (the SYNC_SHARES0 | SYNC_SHARES1 | SYNC_FEE tags: events only)
	if !protocolFee.IsZero() {
		x.creditProtocolFee(inSide, &protocolFee)
	}
	x.commitInLeg(isToken0Out, sw, &reserveInDelta, &residualOut, preOk)
	return lpFee, protocolFee
}

// commitInLeg moves both pricing reserves (the out side down by the residual, the in side up by reserveInDelta
// unless the fee-to-dust path withholds it), asserts the fold domain, mirrors the shares and runs _tweakPriceGated.
//
// port of UniPoolPairSwap._commitInLeg. reserveInDelta and residualOut are uint128.
func (x *call) commitInLeg(isToken0Out bool, sw *sweepResult, reserveInDelta, residualOut *uint256.Int, preOk bool) {
	outSide, inSide := sides(isToken0Out)
	tokenOut, tokenIn := &x.s.Token[outSide], &x.s.Token[inSide]

	// tokenOut.pricingReserve = tokenOut.pricingReserve.rawSub(residualOut): uint128, wrapping
	tokenOut.PricingReserve = fp.RawSub128(&tokenOut.PricingReserve, residualOut)
	// fee-to-dust: a fee-bearing zero-residual harvest over an already-unpriceable curve withholds the credit
	if !sw.ResidualNetIn.IsZero() || !residualOut.IsZero() || reserveInDelta.IsZero() || preOk {
		// tokenIn.pricingReserve = tokenIn.pricingReserve + reserveInDelta: a checked uint128 addition
		tokenIn.PricingReserve = add128(&tokenIn.PricingReserve, reserveInDelta)
	}
	// require(Utils._collateralFoldWithinDomain(s, s.priceScale), UniPoolPairCollateralReserveOverflow())
	if !x.collateralFoldWithinDomain(&x.s.Pair.PriceScale) {
		revert.Throw(revert.ErrUniPoolPairCollateralReserveOverflow)
	}
	x.mirrorSwapShares(inSide, outSide, reserveInDelta, residualOut)
	x.tweakPriceGated(isToken0Out, sw, residualOut, preOk)
}

// tweakPriceGated runs the guarded repeg and requires a priceable commit for a curve leg (the heal-only bar for a
// zero-residual one), then walks the consumed anchor out to walkEnd.
//
// port of UniPoolPairSwap._tweakPriceGated. residualOut is uint128.
func (x *call) tweakPriceGated(isToken0Out bool, sw *sweepResult, residualOut *uint256.Int, preOk bool) {
	priceable := x.tweakPriceGuarded(isToken0Out)
	if sw.ResidualNetIn.IsZero() && residualOut.IsZero() {
		// require(!preOk || priceable, UniPoolPairFeeCommitUnpriceable())
		if preOk && !priceable {
			revert.Throw(revert.ErrUniPoolPairFeeCommitUnpriceable)
		}
	} else if !priceable {
		// require(priceable, UniPoolPairInsufficientSwapLiquidity())
		revert.Throw(revert.ErrUniPoolPairInsufficientSwapLiquidity)
	}
	// if (priceable) State._tagSync(State.SYNC_RESERVE | State.SYNC_ORACLE): events only
	if !sw.WalkEnd.IsZero() {
		x.advanceAnchorToWalkEnd(isToken0Out, &sw.WalkEnd)
	}
}

// advanceAnchorToWalkEnd moves the consumed band anchor (priceSell for a token0-out swap, else priceBuy) out to
// where the anchored curve leg stopped, when that lies outside both the anchor and the committed spot.
//
// port of UniPoolPairSwap._advanceAnchorToWalkEnd.
func (x *call) advanceAnchorToWalkEnd(isToken0Out bool, walkEnd *uint256.Int) {
	p := &x.s.Pair
	anchor := p.PriceBuy
	if isToken0Out {
		anchor = p.PriceSell
	}
	// (uint256 spot,) = PriceEma.spotWadAndD(s, false): the committed spot, from the transaction's spot cache
	spot, _ := x.spotWadAndD(false)
	walked := curve.WalkedAnchor(&anchor, walkEnd, &spot, isToken0Out)
	if walked.Eq(&anchor) {
		return
	}
	if isToken0Out {
		p.PriceSell = walked
	} else {
		p.PriceBuy = walked
	}
	// State._tagSync(State.SYNC_ACCRUAL): events only
}

// mirrorSwapShares folds both reserve deltas into the share ledger: deltaIn credited to inSide, deltaOut debited
// from outSide.
//
// port of UniPoolPairSwap._mirrorSwapShares. deltaIn and deltaOut are uint128.
func (x *call) mirrorSwapShares(inSide, outSide uint8, deltaIn, deltaOut *uint256.Int) {
	// State._creditReserveInflow(tokenIn, deltaIn, 0)
	x.creditReserveInflow(inSide, deltaIn, &zero)
	// State._debitReserveOutflow(tokenOut, deltaOut)
	x.debitReserveOutflow(outSide, deltaOut)
}
