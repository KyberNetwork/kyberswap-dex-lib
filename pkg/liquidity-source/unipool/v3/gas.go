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
	base, logWalls, tickLiquidation, accrual, curveRead, spotRead, dynamicFee, collected, plan, boundary float64
	fill, freshFill, newtonStep, fastPoint, flip, newSlotFlip                                            float64
}

var (
	gasUnhinted = gasModel{base: 207_527, logWalls: 60_795, tickLiquidation: 45_152, accrual: 22_471, curveRead: 33_247,
		spotRead: -20_472, dynamicFee: 6_310, collected: 1_141, plan: 14_504, boundary: 52_456, fill: 58_282,
		freshFill: 16_085, newtonStep: 2_622, fastPoint: 4_698, flip: 8_156, newSlotFlip: 21_929}
	gasHinted = gasModel{base: 289_221, tickLiquidation: 31_920, curveRead: 85_712, spotRead: -30_922,
		dynamicFee: -1_884, collected: 7_214, boundary: 25_971, fill: 39_503, freshFill: -21_962, newtonStep: 1_392,
		fastPoint: 3_550, flip: 36_951, newSlotFlip: 20_301}
)

// laterGas is what a later swap of the transaction on the pair adds to its model's gas: base for the storage the
// earlier swaps left warm, newWay when none of them swapped this way, and warmWall for each wall it writes that one of
// them wrote.
var laterGas = struct{ base, newWay, warmWall float64 }{base: -164_481, newWay: 10_988, warmWall: -48_581}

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
		m.accrual*float64(w.Accruals+w.Projections) + m.curveRead*float64(w.CurveReads) + m.spotRead*float64(w.SpotReads) +
		m.dynamicFee*float64(w.DynamicFees) + m.collected*float64(w.Collected) + m.plan*float64(w.Plans) +
		m.boundary*float64(w.Boundaries) + m.fill*float64(w.Fills) + m.freshFill*float64(w.FreshFills) +
		m.newtonStep*float64(w.CurveSteps.Newton) + m.fastPoint*float64(w.CurveSteps.Fast) + m.flip*float64(w.Flips) +
		m.newSlotFlip*float64(w.NewSlotFlips)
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
