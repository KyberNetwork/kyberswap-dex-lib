package unipoolv3

import (
	"math"
	"slices"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// gasModel is the gas a swapWithHint call adds to a route by the work the swap counts. It is fitted on swaps of the
// deployed pairs traced through a route contract, with each input pulled just before its swap and with every input
// pulled first alike, an over-estimate counted twice an under-estimate: where it misses, it reads slightly low.
type gasModel struct {
	base, logWalls, tickLiquidation, curveRead, spotRead, dynamicFee, collected, plan, boundary float64
	fill, freshFill, newtonStep, fastPoint, flip, newSlotFlip                                   float64

	// warmWall is what a later swap of the transaction adds for each wall it writes that an earlier swap wrote, and
	// firstWarmWall what it adds once more when it writes any of them.
	warmWall, firstWarmWall float64
}

var (
	gasUnhinted = gasModel{base: 215_380, logWalls: 52_620, tickLiquidation: 43_100, curveRead: 30_651,
		spotRead: -19_176, dynamicFee: 6_703, collected: 1_180, plan: 15_215, boundary: 54_669, fill: 59_770,
		freshFill: 18_736, newtonStep: 2_555, fastPoint: 5_017, flip: 8_583, newSlotFlip: 18_314,
		warmWall: -58_020, firstWarmWall: 7_214}
	gasHinted = gasModel{base: 361_259, tickLiquidation: 27_992, curveRead: 52_584, spotRead: -37_482,
		dynamicFee: -5_179, collected: 7_859, boundary: 20_141, fill: 38_684, freshFill: -18_790, newtonStep: 1_543,
		fastPoint: 4_244, flip: 29_492, newSlotFlip: 22_775, warmWall: -23_025, firstWarmWall: -44_623}
)

// accrualGas is what the interest accrual adds to either model's gas, fitted with them: each side whose interest
// accrued, and each side a liquidation plan projected from the accrued state.
var accrualGas = struct{ side, projection float64 }{side: 16_214, projection: 31_214}

// feeGas is what the fee pots add, measured on the pair's frame: each protocol cut of the interest an accrual books,
// each of those cuts that writes its side's fee word from zero, and the FeeSync event the pair emits once when the
// swap marked the pots.
var feeGas = struct{ cut, newPot, sync float64 }{cut: 3_457, newPot: 17_100, sync: 6_118}

// laterGas is what a later swap of the transaction on the pair adds to its model's gas, besides the walls the earlier
// swaps left warm: base for the rest of the storage they left warm, and newWay when none of them swapped this way.
var laterGas = struct{ base, newWay float64 }{base: -168_282, newWay: 11_492}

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
		var warm float64
		for _, wall := range w.Walls {
			if wall.Grid == out && slices.Contains(tx.walls, wall) {
				warm++
			}
		}
		if warm > 0 {
			g += m.firstWarmWall + m.warmWall*warm
		}
	}
	return executorGas + int64(g), kStar
}
