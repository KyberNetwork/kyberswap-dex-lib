package unipoolv3

import (
	"math"
	"slices"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// gasModel is the gas a swapWithHint call adds to a route by the work the swap counts. It is fitted on swaps of the
// deployed pairs traced through a route contract, an over-estimate counted twice an under-estimate: where it misses, it
// reads slightly low.
type gasModel struct {
	base, logWalls, tickLiquidation, curveRead, spotRead, dynamicFee, collected, plan, boundary float64
	fill, freshFill, newtonStep, fastPoint, flip, newSlotFlip                                   float64
}

var (
	gasUnhinted = gasModel{base: 213_739, logWalls: 56_294, tickLiquidation: 42_336, curveRead: 29_354,
		spotRead: -18_285, dynamicFee: 7_318, collected: 1_160, plan: 15_209, boundary: 51_005, fill: 63_459,
		freshFill: 14_505, newtonStep: 2_574, fastPoint: 5_065, flip: 9_976, newSlotFlip: 20_565}
	gasHinted = gasModel{base: 343_755, tickLiquidation: 22_736, curveRead: 65_499, spotRead: -45_771,
		dynamicFee: -3_847, collected: 7_499, boundary: 31_364, fill: 39_307, freshFill: -19_446, newtonStep: 1_326,
		fastPoint: 4_251, flip: 31_929, newSlotFlip: 21_904}
)

// accrualGas is what the interest accrual adds to either model's gas, fitted with them: each side whose interest
// accrued, and each side a liquidation plan projected from the accrued state.
var accrualGas = struct{ side, projection float64 }{side: 15_738, projection: 34_100}

// feeGas is what the fee pots add, measured on the pair's frame: each protocol cut of the interest an accrual books,
// each of those cuts that writes its side's fee word from zero, and the FeeSync event the pair emits once when the
// swap marked the pots.
var feeGas = struct{ cut, newPot, sync float64 }{cut: 3_457, newPot: 17_100, sync: 6_118}

// laterGas is what a later swap of the transaction on the pair adds to its model's gas: base for the storage the
// earlier swaps left warm, newWay when none of them swapped this way, and warmWall for each wall it writes that one of
// them wrote.
var laterGas = struct{ base, newWay, warmWall float64 }{base: -166_223, newWay: 11_423, warmWall: -52_680}

// minHint is the fewest walls a hint saves gas for: below it, checking the hint costs more than the search it spares.
const minHint = 2

// executorGas is what the executor spends on a hop around the pair's call.
const executorGas = 15_674

// txSeen is what the route's earlier swaps on the pair did in the transaction, which the gas of its next swaps
// depends on.
type txSeen struct {
	swapped [2]bool    // the ways it swapped, by the OUT token's index
	walls   []sdk.Wall // the walls it wrote; appended to a copy, as clones share it
}

// add records the swap of info.
func (t *txSeen) add(info *SwapInfo) {
	t.swapped[info.out] = true
	t.walls = append(t.walls[:len(t.walls):len(t.walls)], info.walls...)
}

// swapGas is the hint to pass to the swap of st, 0 for none, and the hop's gas with it. out is the OUT token's index and
// tx what the transaction did on the pair before.
func swapGas(st *sdk.State, tx *txSeen, out uint8, res *sdk.SwapResult) (gas int64, kStar uint16) {
	m := &gasUnhinted
	if res.KStar >= minHint {
		m, kStar = &gasHinted, res.KStar
	}
	w := &res.Work
	g := m.base + m.logWalls*math.Log2(float64(res.KStar)+1) + m.tickLiquidation*float64(w.TickLiquidations) +
		m.curveRead*float64(w.CurveReads) + m.spotRead*float64(w.SpotReads) + m.dynamicFee*float64(w.DynamicFees) +
		m.collected*float64(w.Collected) + m.plan*float64(w.Plans) + m.boundary*float64(w.Boundaries) +
		m.fill*float64(w.Fills) + m.freshFill*float64(w.FreshFills) + m.newtonStep*float64(w.CurveSteps.Newton) +
		m.fastPoint*float64(w.CurveSteps.Fast) + m.flip*float64(w.Flips) + m.newSlotFlip*float64(w.NewSlotFlips) +
		accrualGas.side*float64(w.Accruals) + accrualGas.projection*float64(w.Projections) +
		feeGas.cut*float64(w.InterestCuts) + feeGas.newPot*float64(w.NewPotCuts)
	if w.FeeSyncs > 0 {
		g += feeGas.sync
	}
	if st.Tx.SpotCache.Key.Set {
		g += laterGas.base
		if !tx.swapped[out] {
			g += laterGas.newWay
		}
		for _, wall := range w.Walls {
			if wall.Grid == out && slices.Contains(tx.walls, wall) {
				g += laterGas.warmWall
			}
		}
	}
	return executorGas + int64(g), kStar
}
