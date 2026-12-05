package unipoolv3

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
)

// UniPoolPairLiquidatePreview: the projection that lets a liquidation walk run only if the curve still prices after it.

// planLiquidation previews, from the storage reserves, the walk it guards and classifies every projected commit: planned is
// whether an armed walk previewed work, admits whether every projected commit stays in the curve's priceable domain; a
// refused plan names the sides it parks (a tick the projection walked, or one due at entry); solves are what the admitted
// commit reuses.
//
// port of UniPoolPairLiquidatePreview.planLiquidation and _planWalk, and UniPoolPairLiquidate._parkTicksDue.
func (x *call) planLiquidation(entry entryTicks) (planned, admits, work0, work1 bool, solves planSolves) {
	result := liquidationResult{Reserve0: x.s.Token[0].PricingReserve, Reserve1: x.s.Token[1].PricingReserve}
	pass := x.computeStableLiquidation(&result, entry)
	planned = pass.ArmedWork
	admits = !planned || (!pass.LeftDomain && x.settlesPriced(&result, &pass.Solves))
	if !admits {
		stored := liquidationResult{Reserve0: x.s.Token[0].PricingReserve, Reserve1: x.s.Token[1].PricingReserve}
		due, _ := x.entryTicks(&stored)
		work0 = pass.Last0 != maxInt24 || len(x.s.Loans[0].due(maxInt24, due.Tick0)) != 0
		work1 = pass.Last1 != maxInt24 || len(x.s.Loans[1].due(maxInt24, due.Tick1)) != 0
		x.work.Projections += 2 // the pair seeds the projections again
	}
	return planned, admits, work0, work1, pass.Solves
}

// settlesPriced is whether the walk's final reserves solve inside the priceable domain, off the walk's latest solve
// when it priced those reserves, else a projected solve recorded as the latest.
//
// port of UniPoolPairLiquidatePreview._settlesPriced.
func (x *call) settlesPriced(result *liquidationResult, solves *planSolves) bool {
	settled := solves.Settled
	if !settled.Known || !settled.Reserve0.Eq(&result.Reserve0) || !settled.Reserve1.Eq(&result.Reserve1) {
		settled = x.projectedSolve(&result.Reserve0, &result.Reserve1)
		solves.Settled = settled
	}
	return settled.Status == curve.Priced
}
