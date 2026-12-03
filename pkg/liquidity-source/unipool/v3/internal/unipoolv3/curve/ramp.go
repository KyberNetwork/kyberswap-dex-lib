package curve

import (
	"github.com/holiman/uint256"

	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// The pure core of UniPoolPairRamp: the storage reads become
// parameters (currentAGammaAndD() feeds them from the state), the arithmetic is the source's, checked.

// CheckpointUnsolved is UniPoolPairRamp.CHECKPOINT_UNSOLVED: the invariantDGamma bit that
// flags a checkpoint as not a cold solve of the committed reserves.
const CheckpointUnsolved uint64 = 1 << 63

// CurrentAGamma is the (ann, gamma) at timestamp now, linearly interpolated mid-ramp (Curve _A_gamma()).
//
// port of UniPoolPairRamp._currentAGamma, block.timestamp = now.
func CurrentAGamma(r Ramp, now uint64) (ann, gamma uint256.Int) {
	futureAnn := u64(r.FutureAnn)
	futureGamma := u64(r.FutureGamma)
	t1 := u64(r.FutureTime)
	nowW := u64(now)
	if !nowW.Lt(&t1) {
		return futureAnn, futureGamma
	}
	initialAnn := u64(r.InitialAnn)
	initialGamma := u64(r.InitialGamma)
	t0 := u64(r.InitialTime)
	// totalTime = t1 - s.initialAGammaTime; elapsed = block.timestamp - s.initialAGammaTime
	totalTime := fp.Sub(&t1, &t0)
	elapsed := fp.Sub(&nowW, &t0)
	return interpolate(&initialAnn, &futureAnn, &elapsed, &totalTime),
		interpolate(&initialGamma, &futureGamma, &elapsed, &totalTime)
}

// interpolate is `future > initial ? initial + (future - initial) * elapsed / totalTime
// : initial - (initial - future) * elapsed / totalTime`.
func interpolate(initial, future, elapsed, totalTime *uint256.Int) uint256.Int {
	if future.Gt(initial) {
		t := fp.Sub(future, initial)
		t = fp.Mul(&t, elapsed)
		t = fp.Div(&t, totalTime)
		return fp.Add(initial, &t)
	}
	t := fp.Sub(initial, future)
	t = fp.Mul(&t, elapsed)
	t = fp.Div(&t, totalTime)
	return fp.Sub(initial, &t)
}

// Checkpoint is the cached invariant and its stamp as UniPoolPairRamp reads them from storage: invariantD,
// invariantDAnn, invariantDGamma (bit 63 is CheckpointUnsolved).
type Checkpoint struct {
	D     uint256.Int
	Ann   uint64
	Gamma uint64
}

// CommittedReserves are the storage fields currentAGammaAndD re-solves D from: token0/token1 pricingReserve
// (uint128), precision0/1 and priceScale.
type CommittedReserves struct {
	Reserve0, Reserve1     uint256.Int
	Precision0, Precision1 uint64
	PriceScale             uint256.Int
}

// CurrentAGammaAndD is the current (ann, gamma, D): the checkpoint while its stamp matches (or it is zero), else
// a re-solve of the committed reserves, else (drained or degenerate) the checkpoint kept.
//
// port of UniPoolPairRamp.currentAGammaAndD, its storage reads passed in.
func CurrentAGammaAndD(r Ramp, now uint64, c *Checkpoint, res *CommittedReserves) (ann, gamma, d uint256.Int) {
	ann, gamma = CurrentAGamma(r, now)
	d = c.D
	// if (d_ == 0 || (ann_ == s.invariantDAnn && gamma_ == (s.invariantDGamma & ~CHECKPOINT_UNSOLVED)))
	stampAnn := u64(c.Ann)
	stampGamma := u64(c.Gamma &^ CheckpointUnsolved)
	if d.IsZero() || (ann.Eq(&stampAnn) && gamma.Eq(&stampGamma)) {
		return ann, gamma, d
	}
	// value0 = uint256(s.token0.pricingReserve) * s.precision0
	p0 := u64(res.Precision0)
	value0 := fp.Mul(&res.Reserve0, &p0)
	// value1 = (uint256(s.token1.pricingReserve) * s.precision1).fullMulDiv(s.priceScale, WAD)
	p1 := u64(res.Precision1)
	value1 := fp.Mul(&res.Reserve1, &p1)
	value1 = fp.FullMulDiv(&value1, &res.PriceScale, wad)
	hi := fp.Max(&value0, &value1)
	if hi.Lt(MinX) || hi.Gt(MaxX) {
		return ann, gamma, d
	}
	if dSolved, ok := TryGetD(&ann, &gamma, &value0, &value1); ok {
		d = dSolved
	}
	return ann, gamma, d
}

// SolvedCheckpoint is the checkpoint when it is a cold solve of the committed reserves under (ann, gamma), else
// zero: a flagged stamp never matches (gamma is below 2^63).
//
// port of UniPoolPairRamp._solvedCheckpoint.
func SolvedCheckpoint(c *Checkpoint, ann, gamma *uint256.Int) uint256.Int {
	stampAnn := u64(c.Ann)
	stampGamma := u64(c.Gamma)
	if ann.Eq(&stampAnn) && gamma.Eq(&stampGamma) {
		return c.D
	}
	return zero
}
