package unipoolv3

import (
	"math"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// gasModel is a swapWithHint call's gas by the steps the swap runs, fitted on measured swaps of the deployed pairs.
type gasModel struct {
	base, logWalls                                                             float64
	tickLiquidation, accrual, curveRead, spotRead, plan, boundary, fill, repeg float64
}

var (
	gasUnhinted = gasModel{base: 227_457, logWalls: 110_352, tickLiquidation: 40_267, accrual: 27_250, curveRead: 75_426,
		spotRead: -73_608, plan: 39_445, boundary: 173_756, fill: 64_424, repeg: 43_689}
	gasHinted = gasModel{base: 314_380, logWalls: 32_106, tickLiquidation: 40_114, accrual: 20_813, curveRead: 114_551,
		spotRead: -107_178, boundary: 180_235, fill: 72_074, repeg: 20_810}
)

// minHint is the fewest walls a hint saves gas for: below it, checking the hint costs more than the search it spares.
const minHint = 2

// laterSaving is what a swap costs less when its transaction already swapped on the pair: the storage is warm.
const laterSaving = 130_000

// swapGas is the hint to pass to the swap of st, 0 for none, and the call's gas with it.
func swapGas(st *sdk.State, res *sdk.SwapResult) (gas int64, kStar uint16) {
	m := &gasUnhinted
	if res.KStar >= minHint {
		m, kStar = &gasHinted, res.KStar
	}
	w := &res.Work
	gas = int64(m.base + m.logWalls*math.Log2(float64(res.KStar)+1) + m.tickLiquidation*float64(w.TickLiquidations) +
		m.accrual*float64(w.Accruals) + m.curveRead*float64(w.CurveReads) + m.spotRead*float64(w.SpotReads) +
		m.plan*float64(w.Plans) + m.boundary*float64(w.Boundaries) + m.fill*float64(w.Fills) +
		m.repeg*float64(w.RepegTries))
	if st.Tx.SpotCache.Key.Set {
		gas -= laterSaving
	}
	return gas, kStar
}
