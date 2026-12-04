package unipoolv3

import (
	"math"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// gasModel is the gas of a swapWithHint call by the steps the swap runs: a least-squares fit on 7,313 measured swaps of
// the deployed pairs. On pair states left out of the fit, the estimate is within 10% of the measure for 87% of the
// swaps and within 20% for 99%.
type gasModel struct {
	base, logWalls                                                             float64
	tickLiquidation, accrual, curveRead, spotRead, plan, boundary, fill, repeg float64
}

var (
	gasUnhinted = gasModel{base: 206_458, logWalls: 110_183, tickLiquidation: 39_856, accrual: 27_601, curveRead: 82_374,
		spotRead: -76_423, plan: 42_479, boundary: 176_886, fill: 65_495, repeg: 37_108}
	gasHinted = gasModel{base: 316_430, logWalls: 30_486, tickLiquidation: 40_094, accrual: 20_774, curveRead: 114_973,
		spotRead: -107_370, boundary: 179_095, fill: 72_375, repeg: 19_981}
)

// minHint is the fewest walls a hint saves gas for: it spares the pair the search of how many walls the swap fills, and
// costs a fixed check.
const minHint = 2

// swapGas is the hint to pass to the swap, 0 for none, and the call's gas with it.
func swapGas(res *sdk.SwapResult) (gas int64, kStar uint16) {
	m := &gasUnhinted
	if res.KStar >= minHint {
		m, kStar = &gasHinted, res.KStar
	}
	w := &res.Work
	return int64(m.base + m.logWalls*math.Log2(float64(res.KStar)+1) + m.tickLiquidation*float64(w.TickLiquidations) +
		m.accrual*float64(w.Accruals) + m.curveRead*float64(w.CurveReads) + m.spotRead*float64(w.SpotReads) +
		m.plan*float64(w.Plans) + m.boundary*float64(w.Boundaries) + m.fill*float64(w.Fills) +
		m.repeg*float64(w.RepegTries)), kStar
}
