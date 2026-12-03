//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// The liquidation's checkpoint refresh of UniPoolPairRepeg:
// the part the swap's preamble reaches. The repeg itself (tweakPrice
// and its closure, _capVirtualPrice) is the swap commit's. No `unchecked` block: every operator is checked. The
// CurveCheckpointRefreshed event is not modelled.

// refreshCheckpoint re-solves D at the committed reserves into the spot cache and re-bases the checkpoint and the
// profit baseline on it, gate-free: the stamp, the oracle advance at the held price, the spot re-anchor, the virtual
// price at supply and the xcpProfit scaled by its move, then the ramp debt's discharge. An unpriceable solve keeps
// the checkpoint's values, flags it unsolved and returns false.
//
// port of UniPoolPairRepeg.refreshCheckpoint.
func (x *call) refreshCheckpoint(supply *uint256.Int) bool {
	p := &x.s.Pair
	var dGiven uint256.Int
	{
		ann, gamma := x.currentAGamma()
		// value0 = uint256(s.token0.pricingReserve) * s.precision0
		precision0 := word(p.Precision0)
		value0 := fp.Mul(&x.s.Token[0].PricingReserve, &precision0)
		// value1 = (uint256(s.token1.pricingReserve) * s.precision1).fullMulDiv(s.priceScale, WAD)
		precision1 := word(p.Precision1)
		value1 := fp.Mul(&x.s.Token[1].PricingReserve, &precision1)
		value1 = fp.FullMulDiv(&value1, &p.PriceScale, fp.WAD)
		status, d, liveSpotWad := x.solveValuesCached(&ann, &gamma, &value0, &value1)
		dGiven = d
		if status != curve.Priced || dGiven.Lt(curve.MinD) || dGiven.Gt(curve.MaxD) {
			x.markCheckpointUnsolved()
			return false
		}
		x.checkpointD(&dGiven, &ann, &gamma)
		// _updateOracle(s, s.priceScale): its oracle return is unused here
		priceScale := p.PriceScale
		x.updateOracle(&priceScale)
		p.LastPrices = fp.FullMulDiv(&liveSpotWad, &p.PriceScale, fp.WAD)
	}
	oldVirtualPrice := p.VirtualPrice
	if oldVirtualPrice.IsZero() {
		return true
	}
	// newVirtualPrice = WAD * CryptoSwapMath._getXcp(dGiven, s.priceScale) / supply + 1
	xcp := curve.GetXcp(&dGiven, &p.PriceScale)
	newVirtualPrice := fp.Mul(fp.WAD, &xcp)
	newVirtualPrice = fp.Div(&newVirtualPrice, supply)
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
