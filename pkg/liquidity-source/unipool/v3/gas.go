package unipoolv3

import (
	"math"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// gasModel is the gas a swapWithHint call adds to a route by the work the swap counts. It is fitted on swaps of the
// deployed pairs traced through a route contract, an over-estimate counted twice an under-estimate: where it misses, it
// reads slightly low.
type gasModel struct {
	base, logWalls                                                                       float64
	tickLiquidation, accrual, curveRead, spotRead, curveStep, plan, boundary, fill, flip float64
}

var (
	gasUnhinted = gasModel{base: 154_285, logWalls: 139_354, tickLiquidation: 29_298, accrual: 13_483, curveRead: 76_424,
		spotRead: -55_634, curveStep: 2_963, plan: 20_853, boundary: 89_991, fill: -11_002, flip: 21_388}
	gasHinted = gasModel{base: 264_969, tickLiquidation: 10_748, curveRead: 79_442, spotRead: -15_593, curveStep: 2_351,
		boundary: 61_790, fill: 45_043, flip: 34_952}
)

// minHint is the fewest walls a hint saves gas for: below it, checking the hint costs more than the search it spares.
const minHint = 2

// executorGas is what the executor spends on a hop around the pair's call.
const executorGas = 15_674

// laterSaving is what a swap costs less when its transaction already swapped on the pair: the storage is warm.
const laterSaving = 158_126

// swapGas is the hint to pass to the swap of st, 0 for none, and the hop's gas with it.
func swapGas(st *sdk.State, res *sdk.SwapResult) (gas int64, kStar uint16) {
	m := &gasUnhinted
	if res.KStar >= minHint {
		m, kStar = &gasHinted, res.KStar
	}
	w := &res.Work
	gas = executorGas + int64(m.base+m.logWalls*math.Log2(float64(res.KStar)+1)+
		m.tickLiquidation*float64(w.TickLiquidations)+m.accrual*float64(w.Accruals)+m.curveRead*float64(w.CurveReads)+
		m.spotRead*float64(w.SpotReads)+m.curveStep*float64(w.CurveSteps.Newton)+m.plan*float64(w.Plans)+
		m.boundary*float64(w.Boundaries)+m.fill*float64(w.Fills)+m.flip*float64(w.Flips))
	if st.Tx.SpotCache.Key.Set {
		gas -= laterSaving
	}
	return gas, kStar
}
