package unipoolv3

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// UniPoolPairRamp: the curve parameters at block.timestamp, and the checkpoint of D solved under them.

// checkpointUnsolved is CHECKPOINT_UNSOLVED: the InvariantDGamma bit that flags a checkpoint as not a cold solve of the
// committed reserves.
const checkpointUnsolved uint64 = 1 << 63

// currentAGamma is the (ann, gamma) at block.timestamp, linearly interpolated mid-ramp (Curve _A_gamma()).
//
// port of UniPoolPairRamp._currentAGamma.
func (x *call) currentAGamma() (ann, gamma uint256.Int) {
	x.work.CurveReads++
	return x.rampedAGamma()
}

func (x *call) rampedAGamma() (ann, gamma uint256.Int) {
	p := &x.s.Pair
	if x.now >= p.FutureAGammaTime {
		return word(p.FutureAnn), word(p.FutureGamma)
	}
	now, t0, t1 := word(x.now), word(p.InitialAGammaTime), word(p.FutureAGammaTime)
	totalTime := fp.Sub(&t1, &t0)
	elapsed := fp.Sub(&now, &t0)
	return interpolate(p.InitialAnn, p.FutureAnn, &elapsed, &totalTime),
		interpolate(p.InitialGamma, p.FutureGamma, &elapsed, &totalTime)
}

// interpolate is initial moved toward future by elapsed of totalTime.
func interpolate(initial, future uint64, elapsed, totalTime *uint256.Int) uint256.Int {
	move := word(max(initial, future) - min(initial, future))
	move = fp.Mul(&move, elapsed)
	move = fp.Div(&move, totalTime)
	from := word(initial)
	if future > initial {
		return fp.Add(&from, &move)
	}
	return fp.Sub(&from, &move)
}

// currentAGammaAndD is the current (ann, gamma, D): the checkpoint while its stamp matches (or it is zero), else a
// re-solve of the committed reserves, else (drained or degenerate) the checkpoint kept.
//
// port of UniPoolPairRamp.currentAGammaAndD.
func (x *call) currentAGammaAndD() (ann, gamma, d uint256.Int) {
	p := &x.s.Pair
	ann, gamma = x.rampedAGamma()
	d = p.InvariantD
	// if (d_ == 0 || (ann_ == s.invariantDAnn && gamma_ == (s.invariantDGamma & ~CHECKPOINT_UNSOLVED))): uint256 compares
	stampAnn, stampGamma := word(p.InvariantDAnn), word(p.InvariantDGamma&^checkpointUnsolved)
	if d.IsZero() || (ann.Eq(&stampAnn) && gamma.Eq(&stampGamma)) {
		return ann, gamma, d
	}
	value0, value1 := x.committedValues()
	hi := fp.Max(&value0, &value1)
	if hi.Lt(curve.MinX) || hi.Gt(curve.MaxX) {
		return ann, gamma, d
	}
	if solved, ok := curve.TryGetD(&x.work.CurveSteps, &ann, &gamma, &value0, &value1); ok {
		d = solved
	}
	return ann, gamma, d
}

// committedValues are the committed reserves in the curve's value unit.
func (x *call) committedValues() (value0, value1 uint256.Int) {
	p := &x.s.Pair
	precision0, precision1 := word(p.Precision0), word(p.Precision1)
	value0 = fp.Mul(&x.s.Token[0].PricingReserve, &precision0)
	value1 = fp.Mul(&x.s.Token[1].PricingReserve, &precision1)
	return value0, fp.FullMulDiv(&value1, &p.PriceScale, fp.WAD)
}

// solvedCheckpoint is the checkpoint when it is a cold solve of the committed reserves under (ann, gamma), else zero: a
// flagged stamp never matches.
//
// port of UniPoolPairRamp._solvedCheckpoint.
func (x *call) solvedCheckpoint(ann, gamma *uint256.Int) uint256.Int {
	p := &x.s.Pair
	stampAnn, stampGamma := word(p.InvariantDAnn), word(p.InvariantDGamma)
	if ann.Eq(&stampAnn) && gamma.Eq(&stampGamma) {
		return p.InvariantD
	}
	return zero
}

// checkpointD writes s.invariantD and stamps it with the (ann, gamma) it was solved under.
//
// port of UniPoolPairRamp._checkpointD(Storage,uint256,uint256,uint256).
func (x *call) checkpointD(d, ann, gamma *uint256.Int) {
	p := &x.s.Pair
	p.InvariantD = *d
	p.InvariantDAnn = fp.ToUint64(ann)
	p.InvariantDGamma = fp.ToUint64(gamma)
}

// dischargeRampDebt clears the ramp re-baseline debt (s.futureAGammaTime) once block.timestamp reached it; mid-ramp,
// and at zero (already discharged), it stays.
//
// port of UniPoolPairRamp._dischargeRampDebt.
func (x *call) dischargeRampDebt() {
	if x.now >= x.s.Pair.FutureAGammaTime {
		x.s.Pair.FutureAGammaTime = 0
	}
}
