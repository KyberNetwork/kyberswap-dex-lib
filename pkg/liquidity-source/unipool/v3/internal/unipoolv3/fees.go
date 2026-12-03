//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// The swap-reached part of UniPoolPairFees: the whole-input fee rate a swap resolves once on its pre-sweep state, the committed-curve
// priceability gate and the spread guard's bound. The exact-out and fill-charge amounts, the quote-side commit gate
// and the fee preview are reached by no swap and are not ported. No `unchecked` block: every operator is checked.

// feeParams is FeeParams.
type feeParams struct {
	LpSwapFeePips         uint32 // uint24
	LpSwapOutFeePips      uint32 // uint24
	SwapFeeGamma          uint64
	ProtocolSwapFeePips   uint32 // uint24
	UtilizationFeeMaxPips uint32 // uint24
	UtilizationStartBps   uint16
	FreeReserve0          uint256.Int
	FreeReserve1          uint256.Int
	PriceBuy              uint256.Int
	PriceSell             uint256.Int
}

// feeSnapshot is UniPoolPairFees.FillFeeSnapshot: the pre-sweep rate inputs. Curve is zero
// on the static path, which never reads it.
type feeSnapshot struct {
	Fees  feeParams
	Curve curve.State
}

// swapFeePips is the total fee rate a swap charges on its gross input, resolved once on the pre-swap state.
//
// port of UniPoolPairFees.swapFeePips; amountIn is a uint128.
func (x *call) swapFeePips(isToken0Out bool, amountIn *uint256.Int) uint32 {
	rate, _ := x.fillFeeSnapshot(isToken0Out, amountIn)
	return rate
}

// fillFeeSnapshot is swapFeePips plus the snapshot a partial fill re-rates its charge on.
//
// port of UniPoolPairFees.fillFeeSnapshot; amountIn is a uint128.
func (x *call) fillFeeSnapshot(isToken0Out bool, amountIn *uint256.Int) (uint32, feeSnapshot) {
	var snapshot feeSnapshot
	snapshot.Fees = x.feeParams()
	x.projectRateBand(&snapshot.Fees)
	var i uint8
	if isToken0Out {
		i = 1
	}
	if !isStaticRate(&snapshot.Fees) {
		snapshot.Curve = x.curveState()
	}
	rate := totalSwapFeePips(&snapshot.Curve, i, amountIn, &snapshot.Fees)
	return rate, snapshot
}

// committedPriceable reports whether a fresh solve of the committed pricing reserves succeeds (the solved checkpoint
// verified in place of a cold solve).
//
// port of UniPoolPairFees.committedPriceable and _committedPriceable: the public twin only names the pair's storage.
func (x *call) committedPriceable() bool {
	p := &x.s.Pair
	// value0 = uint256(s.token0.pricingReserve) * s.precision0
	precision0 := word(p.Precision0)
	value0 := fp.Mul(&x.s.Token[0].PricingReserve, &precision0)
	// value1 = (uint256(s.token1.pricingReserve) * s.precision1).fullMulDiv(s.priceScale, WAD)
	precision1 := word(p.Precision1)
	value1 := fp.Mul(&x.s.Token[1].PricingReserve, &precision1)
	value1 = fp.FullMulDiv(&value1, &p.PriceScale, fp.WAD)
	hi := fp.Max(&value0, &value1)
	if hi.Lt(curve.MinX) || hi.Gt(curve.MaxX) {
		return false
	}
	ann, gamma := x.currentAGamma()
	candidate := x.solvedCheckpoint(&ann, &gamma)
	_, ok := curve.TryGetDVerified(&ann, &gamma, &value0, &value1, &candidate)
	return ok
}

// requireSpreadWithinTolerance reverts UniPoolPairExcessiveSpread when the committed spot pReal lies farther than
// tolBps from the lagged anchor (priceBuy after a token0-out swap, priceSell otherwise), relative to the smaller of
// the two.
//
// port of UniPoolPairFees._requireSpreadWithinTolerance.
func (x *call) requireSpreadWithinTolerance(isToken0Out bool, pReal *uint256.Int, tolBps uint16) {
	anchor := &x.s.Pair.PriceSell
	if isToken0Out {
		anchor = &x.s.Pair.PriceBuy
	}
	diff := fp.Dist(pReal, anchor)
	base := fp.Min(pReal, anchor)
	// require(diff * BPS <= uint256(tolBps) * base, UniPoolPairExcessiveSpread())
	lhs := fp.Mul(&diff, fp.BPS)
	tol := word(uint64(tolBps))
	rhs := fp.Mul(&tol, &base)
	if lhs.Gt(&rhs) {
		revert.Throw(revert.ErrUniPoolPairExcessiveSpread)
	}
}

// feeParams is the pair's swap-fee parameters, free reserves read when the surcharge is on.
//
// port of UniPoolPairFees._feeParams.
func (x *call) feeParams() feeParams {
	fees := x.staticFeeParams()
	x.readFreeReserves(&fees)
	return fees
}

// readFreeReserves reads both sides' free reserves into fees, only when the surcharge is on.
//
// port of UniPoolPairFees._readFreeReserves.
func (x *call) readFreeReserves(fees *feeParams) {
	if fees.UtilizationFeeMaxPips != 0 {
		fees.FreeReserve0 = x.freeReserve(0)
		fees.FreeReserve1 = x.freeReserve(1)
	}
}

// totalSwapFeePips is the LP rate (static or dynamic) plus the OUT side's utilization surcharge plus the protocol
// fee, checked below PIPS. i is the input coin.
//
// port of UniPoolPairFees._totalSwapFeePips.
func totalSwapFeePips(c *curve.State, i uint8, amountIn *uint256.Int, fees *feeParams) uint32 {
	// _checkedRate(_lpFeePips(…) + _utilizationFeeOutPips(…) + fees.protocolSwapFeePips), left to right
	lp := lpFeePips(c, i, amountIn, fees)
	surcharge := utilizationFeeOutPips(c, i, amountIn, fees)
	rate := fp.Add(&lp, &surcharge)
	protocol := word(uint64(fees.ProtocolSwapFeePips))
	rate = fp.Add(&rate, &protocol)
	return checkedRate(&rate)
}

// curveState is the Curve V2 pricing state from storage, ramp-aware.
//
// port of UniPoolPairFees._curveState.
func (x *call) curveState() curve.State {
	ann, gamma, d := x.currentAGammaAndD()
	p := &x.s.Pair
	return curve.State{
		Ann:        ann,
		Gamma:      gamma,
		PriceScale: p.PriceScale,
		D:          d,
		Precision0: word(p.Precision0),
		Precision1: word(p.Precision1),
		Reserve0:   x.s.Token[0].PricingReserve,
		Reserve1:   x.s.Token[1].PricingReserve,
	}
}

// projectRateBand moves fees' band anchors to the ones the trade's own preamble advances to, when the surcharge
// reads them and the band has not been advanced in this block.
//
// port of UniPoolPairFees._projectRateBand.
func (x *call) projectRateBand(fees *feeParams) {
	if fees.UtilizationFeeMaxPips != 0 && x.now != x.s.Pair.LastUpdateTimestamp {
		fees.PriceBuy, fees.PriceSell = x.previewBand()
	}
}

// staticFeeParams is the pair's swap-fee parameters with the free reserves left zero.
//
// port of UniPoolPairFees._staticFeeParams.
func (x *call) staticFeeParams() feeParams {
	p := &x.s.Pair
	utilizationFeeMaxPips := p.UtilizationFeeMaxPips
	var startBps uint16
	if utilizationFeeMaxPips != 0 {
		kink := word(uint64(p.UtilizationKinkBps))
		borrowLimitBps := word(uint64(p.BorrowLimitBps))
		startBps = utilizationStartBps(&kink, &borrowLimitBps)
	}
	return feeParams{
		LpSwapFeePips:         p.LpSwapFeePips,
		LpSwapOutFeePips:      p.LpSwapOutFeePips,
		SwapFeeGamma:          p.SwapFeeGamma,
		ProtocolSwapFeePips:   p.ProtocolSwapFeePips,
		UtilizationFeeMaxPips: utilizationFeeMaxPips,
		UtilizationStartBps:   startBps,
		PriceBuy:              p.PriceBuy,
		PriceSell:             p.PriceSell,
	}
}

// lpFeePips is the static LP fee (swapFeeGamma 0) or the Curve V2 dynamic rate at amountIn on the raw reserves.
//
// port of UniPoolPairFees._lpFeePips.
func lpFeePips(c *curve.State, i uint8, amountIn *uint256.Int, fees *feeParams) uint256.Int {
	if fees.SwapFeeGamma == 0 {
		return word(uint64(fees.LpSwapFeePips))
	}
	mid := word(uint64(fees.LpSwapFeePips))
	out := word(uint64(fees.LpSwapOutFeePips))
	feeGamma := word(fees.SwapFeeGamma)
	return curve.GetDynamicFeePips(c, i, amountIn, &mid, &out, &feeGamma)
}

// utilizationFeeOutPips is the OUT side's surcharge over the swap's own drain: the ceiled mean of the ramp before
// the swap and after its drain bound.
//
// port of UniPoolPairFees._utilizationFeeOutPips.
func utilizationFeeOutPips(c *curve.State, i uint8, amountIn *uint256.Int, fees *feeParams) uint256.Int {
	maxPips := word(uint64(fees.UtilizationFeeMaxPips))
	if maxPips.IsZero() {
		return zero
	}
	reserve, free := &c.Reserve0, &fees.FreeReserve0
	if i == 0 {
		reserve, free = &c.Reserve1, &fees.FreeReserve1
	}
	attributed := fp.ZeroFloorSub(reserve, free)
	startBps := word(uint64(fees.UtilizationStartBps))
	drain := drainBound(c, i, amountIn, fees)
	// reserveAfter = drain < free ? reserve - drain : attributed
	reserveAfter := attributed
	if drain.Lt(free) {
		reserveAfter = fp.Sub(reserve, &drain)
	}
	// (_utilizationFeePipsAt(attributed, reserve, …) + _utilizationFeePipsAt(attributed, reserveAfter, …) + 1) / 2
	before := utilizationFeePipsAt(&attributed, reserve, &startBps, &maxPips)
	after := utilizationFeePipsAt(&attributed, &reserveAfter, &startBps, &maxPips)
	sum := fp.Add(&before, &after)
	sum = fp.AddU(&sum, 1)
	return fp.DivU(&sum, 2)
}

// drainBound is an upper bound on the OUT side's pricing reserve a swap of amountIn draws: the input at the consumed
// band anchor, rounded up; 2^256 − 1 for a token1-out swap on a zero priceBuy.
//
// port of UniPoolPairFees._drainBound.
func drainBound(c *curve.State, i uint8, amountIn *uint256.Int, fees *feeParams) uint256.Int {
	if i == 1 {
		// (amountIn * curve.precision1).fullMulDivUp(fees.priceSell, WAD * curve.precision0)
		in := fp.Mul(amountIn, &c.Precision1)
		den := fp.Mul(fp.WAD, &c.Precision0)
		return fp.FullMulDivUp(&in, &fees.PriceSell, &den)
	}
	if fees.PriceBuy.IsZero() {
		return maxUint256
	}
	// (amountIn * curve.precision0).fullMulDivUp(WAD, fees.priceBuy * curve.precision1)
	in := fp.Mul(amountIn, &c.Precision0)
	den := fp.Mul(&fees.PriceBuy, &c.Precision1)
	return fp.FullMulDivUp(&in, fp.WAD, &den)
}

// isStaticRate reports whether the rate is amount-independent: no dynamic fee and no utilization surcharge.
//
// port of UniPoolPairFees._isStaticRate.
func isStaticRate(fees *feeParams) bool {
	return fees.SwapFeeGamma == 0 && fees.UtilizationFeeMaxPips == 0
}

// checkedRate is ratePips as a uint24, reverting UniPoolPairFeeExceedsMax unless it is below PIPS.
//
// port of UniPoolPairFees._checkedRate.
func checkedRate(ratePips *uint256.Int) uint32 {
	if !ratePips.Lt(fp.PIPS) {
		revert.Throw(revert.ErrUniPoolPairFeeExceedsMax)
	}
	return fp.ToUint24(ratePips)
}
