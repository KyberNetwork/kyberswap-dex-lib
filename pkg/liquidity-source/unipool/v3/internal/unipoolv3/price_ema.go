package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// UniPoolPairPriceEma: the price band, the spot and the curve solves on the committed reserves, and the transaction's spot
// cache.

// curveSolve is UniPoolPairPriceEma.CurveSolve: one raw solve of a reserve pair. Key is
// the spot-cache key it ran cold under (Set false: the cache served it).
type curveSolve struct {
	Known       bool
	Reserve0    uint256.Int // uint128
	Reserve1    uint256.Int // uint128
	Status      curve.Priceability
	D           uint256.Int
	LiveSpotWad uint256.Int
	Key         SpotKey
}

// calcDecayedPrice is a band anchor decayed linearly toward pSpot over elapsed of a decay window, rounded down.
//
// port of UniPoolPairPriceEma._calcDecayedPrice.
func calcDecayedPrice(price, pSpot, elapsed, decay *uint256.Int) uint256.Int {
	if !elapsed.Lt(decay) {
		return *pSpot
	}
	// pSpot > price ? price + (pSpot - price).fullMulDiv(elapsed, decay) : price - (price - pSpot).fullMulDiv(…)
	if pSpot.Gt(price) {
		step := fp.Sub(pSpot, price)
		step = fp.FullMulDiv(&step, elapsed, decay)
		return fp.Add(price, &step)
	}
	step := fp.Sub(price, pSpot)
	step = fp.FullMulDiv(&step, elapsed, decay)
	return fp.Sub(price, &step)
}

// advanceBand decays both anchors toward the committed spot and clamps them one way, once per block: skipped at
// elapsed 0 or before the first mint, and on an unpriceable curve. It writes s.priceBuy and s.priceSell, and the spot
// cache through its one solve.
//
// port of UniPoolPairPriceEma._advanceBand.
func (x *call) advanceBand(elapsed *uint256.Int) {
	p := &x.s.Pair
	if elapsed.IsZero() || p.InvariantD.IsZero() {
		return
	}
	c := x.curveFromStorage()
	status, getP := x.solveCommittedCached(&c)
	status, spot := spotOf(status, &getP, &c.PriceScale, false)
	if status != curve.Priced {
		return
	}
	decay := word(p.PriceDecay)
	p.PriceBuy, p.PriceSell = decayBand(&p.PriceBuy, &p.PriceSell, &spot, elapsed, &decay)
}

// decayBand is the band advance's arithmetic: each anchor decayed toward spot, then priceBuy raised to at least it
// and priceSell lowered to at most it; a zero spot holds both.
//
// port of UniPoolPairPriceEma._decayBand.
func decayBand(priceBuy, priceSell, spot, elapsed, decay *uint256.Int) (uint256.Int, uint256.Int) {
	if spot.IsZero() {
		return *priceBuy, *priceSell
	}
	buy := calcDecayedPrice(priceBuy, spot, elapsed, decay)
	buy = fp.Max(&buy, spot)
	sell := calcDecayedPrice(priceSell, spot, elapsed, decay)
	sell = fp.Min(&sell, spot)
	return buy, sell
}

// sweepBasis is the curve leg's pricing state for the sweep on one solve of the pre-swap reserves (the spot cache
// when it holds them): the execution basis, the invariant the residual may reuse (zero when unpriceable or rebased),
// and the pre-swap spot or a one-sided drain's sentinel.
//
// port of UniPoolPairPriceEma.sweepBasis, with _copyRaw as a value copy.
func (x *call) sweepBasis(c *curve.State, isToken0Out bool) (basis curve.State, reserveD uint256.Int, spotOk bool,
	spot uint256.Int) {
	basis = *c
	status, d, liveSpotWad := x.trySolveDAndSpot(c)
	spotOk, spot = spotOrDrainSentinel(c, status, &liveSpotWad)
	if status != curve.Priced {
		return basis, zero, spotOk, spot
	}
	reserveD = d
	if !curve.BasisInDomain(c) {
		return basis, reserveD, spotOk, spot
	}
	// _executionPick(curve.d == d ? liveSpotWad : _getPOnCachedD(curve), …)
	getP := liveSpotWad
	if !c.D.Eq(&d) {
		getP = curve.GetPOnCachedD(c)
	}
	anchor := &x.s.Pair.PriceBuy
	if isToken0Out {
		anchor = &x.s.Pair.PriceSell
	}
	pick := curve.ExecutionPick(&getP, &c.PriceScale, isToken0Out, anchor)
	if !pick.IsZero() && curve.ApplyExecutionBasis(&x.work.CurveSteps, &basis, isToken0Out, &pick) {
		reserveD = zero
	}
	return basis, reserveD, spotOk, spot
}

// spotWad is the live marginal spot on the committed reserves, rounded down; it reverts CryptoSwapInvalidInput on an
// unpriceable curve.
//
// port of UniPoolPairPriceEma.spotWadAndD.
func (x *call) spotWad() uint256.Int {
	status, spot := x.trySpotCommitted()
	if status != curve.Priced {
		revert.Throw(revert.ErrCryptoSwapInvalidInput)
	}
	return spot
}

// projectedSolve is the raw solve of hypothetical pricing reserves, served from the spot cache when that state was
// already solved; its Key is set only when it ran cold.
//
// port of UniPoolPairPriceEma.projectedSolve.
func (x *call) projectedSolve(reserve0, reserve1 *uint256.Int) (solve curveSolve) {
	c := x.projectedCurve(reserve0, reserve1)
	value0, value1 := curve.ValueBalances(&c)
	key := spotCacheKey(&c.Ann, &c.Gamma, &value0, &value1)
	var hit bool
	hit, solve.Status, solve.D, solve.LiveSpotWad = x.cachedSpotSolve(&key)
	if !hit {
		solve.Status, solve.D, solve.LiveSpotWad = curve.SolveDAndSpot(&x.work.CurveSteps, &c.Ann, &c.Gamma, &value0, &value1, &zero)
		solve.Key = key
	}
	solve.Known, solve.Reserve0, solve.Reserve1 = true, *reserve0, *reserve1
	return solve
}

// projectedCurve is the curve at a projection's reserves: ramp-aware ann and gamma, committed priceScale, d 0.
//
// port of UniPoolPairPriceEma._projectedCurve.
func (x *call) projectedCurve(reserve0, reserve1 *uint256.Int) curve.State {
	ann, gamma := x.currentAGamma()
	p := &x.s.Pair
	return curve.State{
		Ann:        ann,
		Gamma:      gamma,
		PriceScale: p.PriceScale,
		Precision0: word(p.Precision0),
		Precision1: word(p.Precision1),
		Reserve0:   *reserve0,
		Reserve1:   *reserve1,
	}
}

// trySpotCommitted is the committed reserves' spot, rounded down, their solved checkpoint verified in place of a
// re-solve.
//
// port of UniPoolPairPriceEma._trySpotCommitted and _trySolveCommitted.
func (x *call) trySpotCommitted() (curve.Priceability, uint256.Int) {
	c := x.curveFromStorage()
	value0, value1 := curve.ValueBalances(&c)
	key := spotCacheKey(&c.Ann, &c.Gamma, &value0, &value1)
	hit, status, _, liveSpotWad := x.cachedSpotSolve(&key)
	if !hit {
		candidate := x.solvedCheckpoint(&c.Ann, &c.Gamma)
		status, _, liveSpotWad = curve.SolveDAndSpot(&x.work.CurveSteps, &c.Ann, &c.Gamma, &value0, &value1, &candidate)
	}
	return spotOf(status, &liveSpotWad, &c.PriceScale, false)
}

// spotOf is a solved state's band-orientation spot: zero unless Priced, and OutOfBounds for a priced state whose
// get_p is zero.
//
// port of UniPoolPairPriceEma._spotOf.
func spotOf(status curve.Priceability, liveSpotWad, priceScale *uint256.Int, roundUp bool) (curve.Priceability,
	uint256.Int) {
	if status != curve.Priced {
		return status, zero
	}
	if liveSpotWad.IsZero() {
		return curve.OutOfBounds, zero
	}
	return status, curve.SpotFromGetP(liveSpotWad, priceScale, roundUp)
}

// spotOrDrainSentinel is a solved state's spot, or on a one-sided drain the extreme sentinel (0 when token0 is
// drained, 2^256 − 1 when token1 is); ok false only when unpriceable and not one-sidedly drained.
//
// port of UniPoolPairPriceEma._spotOrDrainSentinel.
func spotOrDrainSentinel(c *curve.State, status curve.Priceability, liveSpotWad *uint256.Int) (bool, uint256.Int) {
	if status == curve.Priced && !liveSpotWad.IsZero() {
		return true, fp.FullMulDiv(liveSpotWad, &c.PriceScale, fp.WAD)
	}
	if c.Reserve0.IsZero() != c.Reserve1.IsZero() {
		if c.Reserve0.IsZero() {
			return true, zero
		}
		return true, fp.MaxUint256
	}
	return false, zero
}

// curveFromStorage is the committed curve: committed pricing reserves, ramp-aware ann and gamma, d 0.
//
// port of UniPoolPairPriceEma._curveFromStorage.
func (x *call) curveFromStorage() curve.State {
	return x.projectedCurve(&x.s.Token[0].PricingReserve, &x.s.Token[1].PricingReserve)
}

// solveValuesCached is the classified cold solve of value-unit balances, from the spot cache on a hit, written to
// it on a miss.
//
// port of UniPoolPairPriceEma._solveValuesCached.
func (x *call) solveValuesCached(ann, gamma, value0, value1 *uint256.Int) (curve.Priceability, uint256.Int,
	uint256.Int) {
	key := spotCacheKey(ann, gamma, value0, value1)
	if hit, status, d, liveSpotWad := x.cachedSpotSolve(&key); hit {
		return status, d, liveSpotWad
	}
	status, d, liveSpotWad := curve.SolveDAndSpot(&x.work.CurveSteps, ann, gamma, value0, value1, &zero)
	x.setSpotCache(&key, status, &d, &liveSpotWad)
	return status, d, liveSpotWad
}

// cacheSolvedValues records a priced cold solve the caller holds under the spot cache's key, and returns its get_p.
//
// port of UniPoolPairPriceEma._cacheSolvedValues.
func (x *call) cacheSolvedValues(ann, gamma, value0, value1, d *uint256.Int) uint256.Int {
	liveSpotWad := curve.GetP(ann, gamma, value0, value1, d)
	key := spotCacheKey(ann, gamma, value0, value1)
	x.setSpotCache(&key, curve.Priced, d, &liveSpotWad)
	return liveSpotWad
}

// seedSpotCache records a cold solve under the key it ran for; one the cache served records nothing.
//
// port of UniPoolPairPriceEma._seedSpotCache.
func (x *call) seedSpotCache(solve *curveSolve) {
	if solve.Key.Set {
		x.setSpotCache(&solve.Key, solve.Status, &solve.D, &solve.LiveSpotWad)
	}
}

// trySolveDAndSpot is the classified cold solve of c's reserves, from the spot cache on a hit (c.D is ignored).
//
// port of UniPoolPairPriceEma._trySolveDAndSpot.
func (x *call) trySolveDAndSpot(c *curve.State) (curve.Priceability, uint256.Int, uint256.Int) {
	value0, value1 := curve.ValueBalances(c)
	key := spotCacheKey(&c.Ann, &c.Gamma, &value0, &value1)
	hit, status, d, liveSpotWad := x.cachedSpotSolve(&key)
	if !hit {
		status, d, liveSpotWad = curve.SolveDAndSpot(&x.work.CurveSteps, &c.Ann, &c.Gamma, &value0, &value1, &zero)
	}
	return status, d, liveSpotWad
}

// solveCommittedCached is the classified solve of the committed reserves, their solved checkpoint verified in place of a
// re-solve, from the spot cache on a hit, written to it on a miss.
//
// port of UniPoolPairPriceEma._solveCommittedCached.
func (x *call) solveCommittedCached(c *curve.State) (curve.Priceability, uint256.Int) {
	x.work.SpotReads++
	value0, value1 := curve.ValueBalances(c)
	key := spotCacheKey(&c.Ann, &c.Gamma, &value0, &value1)
	if hit, status, _, liveSpotWad := x.cachedSpotSolve(&key); hit {
		return status, liveSpotWad
	}
	candidate := x.solvedCheckpoint(&c.Ann, &c.Gamma)
	status, d, liveSpotWad := curve.SolveDAndSpot(&x.work.CurveSteps, &c.Ann, &c.Gamma, &value0, &value1, &candidate)
	x.setSpotCache(&key, status, &d, &liveSpotWad)
	return status, liveSpotWad
}

// setSpotCache writes the transaction's spot cache.
//
// port of UniPoolPairPriceEma._setSpotCache.
func (x *call) setSpotCache(key *SpotKey, status curve.Priceability, d, liveSpotWad *uint256.Int) {
	x.s.Tx.SpotCache = SpotCache{Key: *key, Status: status, D: *d, LiveSpotWad: *liveSpotWad}
}

// spotCacheKey is the spot cache's key.
//
// port of UniPoolPairPriceEma._spotCacheKey.
func spotCacheKey(ann, gamma, value0, value1 *uint256.Int) SpotKey {
	return SpotKey{Set: true, Value0: *value0, Value1: *value1, Ann: *ann, Gamma: *gamma}
}

// cachedSpotSolve reads the spot cache: a hit only when it holds exactly key's state.
//
// port of UniPoolPairPriceEma._cachedSpotSolve.
func (x *call) cachedSpotSolve(key *SpotKey) (hit bool, status curve.Priceability, d, liveSpotWad uint256.Int) {
	sc := &x.s.Tx.SpotCache
	if sc.Key != *key {
		return false, curve.Priced, zero, zero
	}
	return true, sc.Status, sc.D, sc.LiveSpotWad
}
