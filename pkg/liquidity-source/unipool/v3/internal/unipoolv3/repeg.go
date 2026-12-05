package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// UniPoolPairRepeg: the profit accrual and the bounded step of the price scale toward the oracle after a swap.

// Read-only words of the repeg. Never the receiver of a uint256 operation.
var (
	// minPriceScale is UniPoolPairConstants.MIN_PRICE_SCALE = 2 * WAD / MIN_X_RATIO.
	minPriceScale = word(20_000)
	// wadPerBps is WAD / BPS, 1e14.
	wadPerBps = word(100_000_000_000_000)
	// five is the literal of norm / 5.
	five = word(5)
)

// maxUint16 is type(uint16).max, the spread tolerance that disables the guard.
const maxUint16 = 1<<16 - 1

// repegPreamble is UniPoolPairRepeg.RepegPreamble: the outputs of _runPreamble. When
// Priceable is false every other field is undefined.
type repegPreamble struct {
	Priceable                                                   bool
	Ann, Gamma, X0, X1, PriceScale, PriceOracle, Supply, DGiven uint256.Int
	LiveSpotWad, VirtualPrice, XcpProfit                        uint256.Int
}

// repegCandidate is UniPoolPairRepeg.RepegCandidate: a solved repeg step; Ok false when
// no step exists.
type repegCandidate struct {
	PNew, X1, NewD, NewVirtualPrice uint256.Int
	Ok                              bool
}

// tweakPriceGuarded runs _tweakPrice, then the spread guard on the spot it committed; it returns whether the
// committed reserves price.
//
// port of UniPoolPairRepeg.tweakPriceGuarded.
func (x *call) tweakPriceGuarded(isToken0Out bool) bool {
	priceable, liveSpotWad, priceScale := x.tweakPrice()
	x.validateSpreads(isToken0Out, &liveSpotWad, &priceScale)
	return priceable
}

// tweakPrice advances the oracle and the spot, accrues the LP profit and, past the one-step-per-block, parked and
// profit gates, tries a repeg step; otherwise it checkpoints D and the virtual price. It returns whether the
// committed reserves price, and the committed state's get_p and price scale (both 0 when not).
//
// port of UniPoolPairRepeg._tweakPrice.
func (x *call) tweakPrice() (priceable bool, liveSpotWad, priceScale uint256.Int) {
	var pre repegPreamble
	x.runPreamble(&pre)
	if !pre.Priceable {
		return false, zero, zero
	}
	priceable = true
	p := &x.s.Pair
	// uint256 margin = p.virtualPrice.zeroFloorSub(s.allowedExtraProfit)
	allowedExtraProfit := word(p.AllowedExtraProfit)
	margin := fp.ZeroFloorSub(&pre.VirtualPrice, &allowedExtraProfit)
	if p.LastStepTimestamp < x.now && x.s.Tx.Parked == [2]bool{} &&
		profitGatePassed(&margin, &pre.XcpProfit) {
		var committed bool
		committed, liveSpotWad, priceScale = x.tryRepeg(&pre)
		if committed {
			return true, liveSpotWad, priceScale
		}
	}
	x.checkpointD(&pre.DGiven, &pre.Ann, &pre.Gamma)
	p.VirtualPrice = pre.VirtualPrice
	return priceable, pre.LiveSpotWad, pre.PriceScale
}

// runPreamble solves the committed reserves into the spot cache and, when they price, advances the oracle, records
// the spot, accrues the profit and discharges the ramp debt. pre is zero on entry; the struct is filled in place, as
// the Solidity fills its memory return.
//
// port of UniPoolPairRepeg._runPreamble.
func (x *call) runPreamble(pre *repegPreamble) {
	p := &x.s.Pair
	pre.PriceScale = p.PriceScale
	pre.Ann, pre.Gamma = x.currentAGamma()
	pre.X0, pre.X1 = x.committedValues()
	var status curve.Priceability
	status, pre.DGiven, pre.LiveSpotWad = x.solveValuesCached(&pre.Ann, &pre.Gamma, &pre.X0, &pre.X1)
	if status != curve.Priced {
		// drained-domain skip: the whole cached checkpoint kept
		return
	}
	pre.PriceOracle = x.updateOracle(&pre.PriceScale)
	// s.lastPrices = p_.liveSpotWad.fullMulDiv(p_.priceScale, WAD)
	p.LastPrices = fp.FullMulDiv(&pre.LiveSpotWad, &pre.PriceScale, fp.WAD)
	pre.Supply = p.LpSupply
	pre.VirtualPrice, pre.XcpProfit = x.accrueProfit(&pre.DGiven, &pre.Supply)
	p.XcpProfit = pre.XcpProfit
	x.dischargeRampDebt()
	pre.Priceable = true
}

// accrueProfit is the LP virtual price WAD·xcp(D)/supply + 1 and the profit scaled by its move since the stored
// checkpoint; it reverts UniPoolPairVirtualPriceDecreased on a decrease while no ramp debt is open.
//
// port of UniPoolPairRepeg._accrueProfit.
func (x *call) accrueProfit(dGiven, supply *uint256.Int) (virtualPrice, xcpProfit uint256.Int) {
	p := &x.s.Pair
	if p.VirtualPrice.IsZero() {
		return *fp.WAD, *fp.WAD
	}
	// virtualPrice_ = WAD * CryptoSwapMath._getXcp(dGiven, priceScale) / supply + 1
	xcp := curve.GetXcp(dGiven, &p.PriceScale)
	virtualPrice = fp.Mul(fp.WAD, &xcp)
	virtualPrice = fp.Div(&virtualPrice, supply)
	virtualPrice = fp.AddU(&virtualPrice, 1)
	// xcpProfit_ = s.xcpProfit.fullMulDiv(virtualPrice_, oldVirtualPrice)
	xcpProfit = fp.FullMulDiv(&p.XcpProfit, &virtualPrice, &p.VirtualPrice)
	// require(virtualPrice_ >= oldVirtualPrice || rampDebtOpen, UniPoolPairVirtualPriceDecreased())
	if virtualPrice.Lt(&p.VirtualPrice) && p.FutureAGammaTime == 0 {
		revert.Throw(revert.ErrUniPoolPairVirtualPriceDecreased)
	}
	return virtualPrice, xcpProfit
}

// profitGatePassed is the Curve profit gate value² > xcpProfit·WAD on the exact 512-bit products.
//
// port of UniPoolPairRepeg._profitGatePassed.
func profitGatePassed(value, xcpProfit *uint256.Int) bool {
	squareHi, squareLo := fp.FullMul(value, value)
	boundHi, boundLo := fp.FullMul(xcpProfit, fp.WAD)
	if squareHi.Eq(&boundHi) {
		return squareLo.Gt(&boundLo)
	}
	return squareHi.Gt(&boundHi)
}

// tryRepeg solves the bounded step toward the oracle and commits it only above break-even with the reserved LP
// profit intact. It returns whether it committed, and the committed state's get_p and price scale (0 when not).
//
// port of UniPoolPairRepeg._tryRepeg.
func (x *call) tryRepeg(pre *repegPreamble) (committed bool, liveSpotWad, priceScale uint256.Int) {
	x.work.RepegTries++
	var c repegCandidate
	x.solveRepegCandidate(pre, &c)
	if !c.Ok {
		return false, zero, zero
	}
	// commit only above break-even AND with the reserved LP profit intact
	if c.NewVirtualPrice.Gt(fp.WAD) && profitGatePassed(&c.NewVirtualPrice, &pre.XcpProfit) {
		liveSpotWad = x.commitRepeg(pre, &c)
		committed = true
		priceScale = c.PNew
	}
	return committed, liveSpotWad, priceScale
}

// candidatePNew is the bounded step's target scale: a fraction adjustmentStep/norm of the way from the scale to the
// oracle, the step at least the stored adjustmentStep and a fifth of the distance, at most _maxStep; 0 when the
// scale is already within the step, or the candidate falls under MIN_PRICE_SCALE or floors back onto the scale.
//
// port of UniPoolPairRepeg._candidatePNew.
func (x *call) candidatePNew(pre *repegPreamble) uint256.Int {
	p := &x.s.Pair
	priceScale := &pre.PriceScale
	priceOracle := &pre.PriceOracle
	// norm = priceOracle * WAD / priceScale; norm = |norm − WAD|
	norm := fp.Mul(priceOracle, fp.WAD)
	norm = fp.Div(&norm, priceScale)
	if norm.Gt(fp.WAD) {
		norm = fp.Sub(&norm, fp.WAD)
	} else {
		norm = fp.Sub(fp.WAD, &norm)
	}
	// adjustmentStep = max(s.adjustmentStep, norm / 5)
	stored := word(p.AdjustmentStep)
	fifth := fp.Div(&norm, &five)
	adjustmentStep := fp.Max(&stored, &fifth)
	if !norm.Gt(&adjustmentStep) {
		return zero
	}
	// adjustmentStep = min(adjustmentStep, _maxStep(s.swapPriceToleranceBps))
	ms := maxStep(p.SwapPriceToleranceBps)
	adjustmentStep = fp.Min(&adjustmentStep, &ms)
	// pNew_ = (priceScale * (norm - adjustmentStep) + adjustmentStep * priceOracle) / norm
	rest := fp.Sub(&norm, &adjustmentStep)
	held := fp.Mul(priceScale, &rest)
	moved := fp.Mul(&adjustmentStep, priceOracle)
	pNew := fp.Add(&held, &moved)
	pNew = fp.Div(&pNew, &norm)
	if pNew.Lt(&minPriceScale) {
		return zero
	}
	if pNew.Eq(priceScale) {
		return zero
	}
	return pNew
}

// maxStep is the largest repeg step (WAD fraction): half the spread tolerance, unbounded with the guard disabled.
//
// port of UniPoolPairRepeg._maxStep.
func maxStep(swapPriceToleranceBps uint16) uint256.Int {
	if swapPriceToleranceBps == maxUint16 {
		return fp.MaxUint256
	}
	// maxStep_ = uint256(swapPriceToleranceBps) * (WAD / BPS) / 2
	tol := word(uint64(swapPriceToleranceBps))
	m := fp.Mul(&tol, &wadPerBps)
	return fp.DivU(&m, 2)
}

// validateSpreads runs the spread guard on the spot _tweakPrice committed, without re-solving the state; it skips
// with the guard disabled or an unpriced commit (liveSpotWad 0).
//
// port of UniPoolPairRepeg._validateSpreads.
func (x *call) validateSpreads(isToken0Out bool, liveSpotWad, priceScale *uint256.Int) {
	tolBps := x.s.Pair.SwapPriceToleranceBps
	if tolBps == maxUint16 || liveSpotWad.IsZero() {
		return
	}
	spot := curve.SpotFromGetP(liveSpotWad, priceScale, false)
	x.requireSpreadWithinTolerance(isToken0Out, &spot, tolBps)
}

// solveRepegCandidate solves the step on the committed reserves: the candidate scale, the fold domain at it, coin1's
// value-unit balance at it from the raw reserve, D re-solved there and the virtual price at it. c.Ok false when no
// step exists.
//
// port of UniPoolPairRepeg._solveRepegCandidate. c is zero on entry, filled in place.
func (x *call) solveRepegCandidate(pre *repegPreamble, c *repegCandidate) {
	pNew := x.candidatePNew(pre)
	if pNew.IsZero() || !x.collateralFoldWithinDomain(&pNew) {
		return
	}
	// x1Candidate = (reserve1 * s.precision1).fullMulDiv(pNew, WAD)
	precision1 := word(x.s.Pair.Precision1)
	x1Candidate := fp.Mul(&x.s.Token[1].PricingReserve, &precision1)
	x1Candidate = fp.FullMulDiv(&x1Candidate, &pNew, fp.WAD)
	newD, okD := curve.TryGetD(&x.work.CurveSteps, &pre.Ann, &pre.Gamma, &pre.X0, &x1Candidate)
	if !okD {
		return
	}
	c.PNew = pNew
	c.X1 = x1Candidate
	c.NewD = newD
	// c_.newVirtualPrice = WAD * CryptoSwapMath._getXcp(newD, pNew) / p.supply
	xcp := curve.GetXcp(&newD, &pNew)
	nvp := fp.Mul(fp.WAD, &xcp)
	c.NewVirtualPrice = fp.Div(&nvp, &pre.Supply)
	c.Ok = true
}

// commitRepeg writes a solved candidate: D with its (ann, gamma) stamp, the virtual price, the price scale and the
// step's date, then caches the committed balances' cold solve and returns its get_p.
//
// port of UniPoolPairRepeg._commitRepeg.
func (x *call) commitRepeg(pre *repegPreamble, c *repegCandidate) uint256.Int {
	p := &x.s.Pair
	x.checkpointD(&c.NewD, &pre.Ann, &pre.Gamma)
	p.VirtualPrice = c.NewVirtualPrice
	p.PriceScale = c.PNew
	// s.lastStepTimestamp = block.timestamp.toUint40()
	now := word(x.now)
	p.LastStepTimestamp = fp.ToUint40(&now)
	return x.cacheSolvedValues(&pre.Ann, &pre.Gamma, &pre.X0, &c.X1, &c.NewD)
}

// refreshCheckpoint re-solves D at the committed reserves into the spot cache and re-bases the checkpoint and the
// profit baseline on it, gate-free: the stamp, the oracle advance at the held price, the spot re-anchor, the virtual
// price and the xcpProfit scaled by its move, then the ramp debt's discharge. An unpriceable solve keeps the checkpoint's
// values, flags it unsolved and returns false.
//
// port of UniPoolPairRepeg.refreshCheckpoint.
func (x *call) refreshCheckpoint() bool {
	p := &x.s.Pair
	ann, gamma := x.currentAGamma()
	value0, value1 := x.committedValues()
	status, d, liveSpotWad := x.solveValuesCached(&ann, &gamma, &value0, &value1)
	if status != curve.Priced || d.Lt(curve.MinD) || d.Gt(curve.MaxD) {
		p.InvariantDGamma |= checkpointUnsolved
		return false
	}
	x.checkpointD(&d, &ann, &gamma)
	priceScale := p.PriceScale
	x.updateOracle(&priceScale)
	p.LastPrices = fp.FullMulDiv(&liveSpotWad, &p.PriceScale, fp.WAD)
	oldVirtualPrice := p.VirtualPrice
	if oldVirtualPrice.IsZero() {
		return true
	}
	// newVirtualPrice = WAD * CryptoSwapMath._getXcp(dGiven, s.priceScale) / supply + 1
	xcp := curve.GetXcp(&d, &p.PriceScale)
	newVirtualPrice := fp.Mul(fp.WAD, &xcp)
	newVirtualPrice = fp.Div(&newVirtualPrice, &p.LpSupply)
	newVirtualPrice = fp.AddU(&newVirtualPrice, 1)
	p.XcpProfit = fp.FullMulDiv(&p.XcpProfit, &newVirtualPrice, &oldVirtualPrice)
	p.VirtualPrice = newVirtualPrice
	x.dischargeRampDebt()
	return true
}

// updateOracle EMA-advances s.priceOracle toward s.lastPrices over the time since s.priceTimestamp and stamps
// block.timestamp, once per block: a later call of the same block returns the stored oracle.
//
// port of UniPoolPairRepeg._updateOracle.
func (x *call) updateOracle(priceScale *uint256.Int) uint256.Int {
	p := &x.s.Pair
	lastTS := p.PriceTimestamp
	if lastTS >= x.now {
		return p.PriceOracle
	}
	oracle := x.emaOracle(priceScale, lastTS)
	p.PriceOracle = oracle
	now := word(x.now)
	p.PriceTimestamp = fp.ToUint40(&now)
	return oracle
}

// emaOracle is the oracle EMA-advanced from lastTS to block.timestamp: alpha = e^(−dt/maTime), the spot fed in
// capped at twice priceScale.
//
// port of UniPoolPairRepeg._emaOracle.
func (x *call) emaOracle(priceScale *uint256.Int, lastTS uint64) uint256.Int {
	p := &x.s.Pair
	// alpha = uint256(expWad(-int256((block.timestamp - lastTs) * WAD / s.maTime))): the int256 and uint256 casts
	// reinterpret the word, the unary minus is checked
	now, last := word(x.now), word(lastTS)
	t := fp.Sub(&now, &last)
	t = fp.Mul(&t, fp.WAD)
	maTime := word(p.MaTime)
	t = fp.Div(&t, &maTime)
	t = fp.Neg(&t)
	alpha := fp.ExpWad(&t)
	// cap = 2 * priceScale
	capPrice := fp.MulU(priceScale, 2)
	lastP := p.LastPrices
	if lastP.Gt(&capPrice) {
		lastP = capPrice
	}
	// (lastP * (WAD - alpha) + s.priceOracle * alpha) / WAD
	keep := fp.Sub(fp.WAD, &alpha)
	held := fp.Mul(&lastP, &keep)
	prior := fp.Mul(&p.PriceOracle, &alpha)
	sum := fp.Add(&held, &prior)
	return fp.Div(&sum, fp.WAD)
}
