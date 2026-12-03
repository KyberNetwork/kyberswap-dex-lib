//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
)

// The swap-reached part of UniPoolPairLiquidatePreview: the plan-first domain gate the preamble's walk delegatecalls. The twin's bodies are in
// liquidate.go, as they are in UniPoolPairLiquidate; this library only hosts the entry. Not ported, reached by no
// swap: previewReserves, previewMintBasis, projectSide, projectSideWithPreamble, projectPreamble, previewPreamble,
// _previewLiquidation and _projectFrom (the views).

// planLiquidation previews the walk it guards (the bounded preamble convergence, or the keeper's single pass) and
// classifies every projected commit: planned is whether an armed walk previewed work, admits whether every
// projected commit stays in the curve's priceable domain; a refused plan names the sides it parks (a tick the
// projection walked, or one due at entry); solves are what the admitted commit reuses.
//
// port of UniPoolPairLiquidatePreview.planLiquidation: an external library
// function, so entry and state arrive as the ABI's copies. budget is the uint256 the walks compare against.
func (x *call) planLiquidation(budget *uint256.Int, state *updatedState, untilStable bool, entry entryTicks) (planned,
	admits, work0, work1 bool, solves planSolves) {
	_, pass, planned, admits, work0, work1 := x.planWalk(budget, state, untilStable, entry)
	return planned, admits, work0, work1, pass.Solves
}

// planWalk runs the preview the plan classifies, from the storage reserves: the walk's result and projections, the
// verdict, and on a refusal the parked sides at the untouched reserves with the projections re-seeded unwalked.
//
// port of UniPoolPairLiquidatePreview._planWalk.
func (x *call) planWalk(budget *uint256.Int, state *updatedState, untilStable bool, entry entryTicks) (
	result liquidationResult, pass previewPass, planned, admits, work0, work1 bool) {
	result.Reserve0 = x.s.Token[0].PricingReserve
	result.Reserve1 = x.s.Token[1].PricingReserve
	if !entry.Known {
		entry, _ = x.entryTicks(state, &result)
	}
	if untilStable {
		pass = x.computeStableLiquidation(budget, state, &result, entry)
	} else {
		pass = x.computeSinglePass(budget, state, &result, entry)
	}
	planned = pass.ArmedWork
	admits = !planned || (!pass.LeftDomain && x.settlesPriced(&result, &pass.Solves))
	if !admits {
		var parked liquidationResult
		parked.Reserve0 = x.s.Token[0].PricingReserve
		parked.Reserve1 = x.s.Token[1].PricingReserve
		x.parkTicksDue(state, &parked, maxInt24, maxInt24)
		work0 = pass.Last0 != maxInt24 || parked.Parked0
		work1 = pass.Last1 != maxInt24 || parked.Parked1
		parked.Parked0, parked.Parked1 = work0, work1
		result = parked
		pass = x.seedPreview(state)
	}
	return result, pass, planned, admits, work0, work1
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
