//nolint:unused // reached through SwapExactIn once the swap commit is ported
package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
)

// The storage reads of UniPoolPairRamp: the arithmetic is package curve's
// (curve.CurrentAGamma, curve.CurrentAGammaAndD, curve.SolvedCheckpoint); these methods feed it the pair's fields.

// ramp is the A/gamma ramp window as UniPoolPairRamp._currentAGamma reads it.
func (x *call) ramp() curve.Ramp {
	p := &x.s.Pair
	return curve.Ramp{
		InitialAnn: p.InitialAnn, InitialGamma: p.InitialGamma, InitialTime: p.InitialAGammaTime,
		FutureAnn: p.FutureAnn, FutureGamma: p.FutureGamma, FutureTime: p.FutureAGammaTime,
	}
}

// currentAGamma is the (ann, gamma) at block.timestamp.
//
// port of UniPoolPairRamp._currentAGamma: its storage reads.
func (x *call) currentAGamma() (ann, gamma uint256.Int) {
	return curve.CurrentAGamma(x.ramp(), x.now)
}

// currentAGammaAndD is the current (ann, gamma, D): the checkpoint while its stamp matches, else a re-solve of the
// committed reserves, else the checkpoint kept.
//
// port of UniPoolPairRamp.currentAGammaAndD: its storage reads.
func (x *call) currentAGammaAndD() (ann, gamma, d uint256.Int) {
	p := &x.s.Pair
	ck := curve.Checkpoint{D: p.InvariantD, Ann: p.InvariantDAnn, Gamma: p.InvariantDGamma}
	res := curve.CommittedReserves{
		Reserve0: x.s.Token[0].PricingReserve, Reserve1: x.s.Token[1].PricingReserve,
		Precision0: p.Precision0, Precision1: p.Precision1, PriceScale: p.PriceScale,
	}
	return curve.CurrentAGammaAndD(x.ramp(), x.now, &ck, &res)
}

// solvedCheckpoint is s.invariantD when its stamp is (ann, gamma) unflagged, else zero.
//
// port of UniPoolPairRamp._solvedCheckpoint: its storage reads.
func (x *call) solvedCheckpoint(ann, gamma *uint256.Int) uint256.Int {
	p := &x.s.Pair
	ck := curve.Checkpoint{D: p.InvariantD, Ann: p.InvariantDAnn, Gamma: p.InvariantDGamma}
	return curve.SolvedCheckpoint(&ck, ann, gamma)
}
