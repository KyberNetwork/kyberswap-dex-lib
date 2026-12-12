// Package execmath ports the part of UniPoolPairExecMath a swap reaches: the math of a limit-order bucket.
package execmath

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// The constants of UniPoolPairExecMath. Read only: never the receiver of a uint256 operation.
var (
	// MinEntryFactor is MIN_ENTRY_FACTOR = RAY / 1e9.
	MinEntryFactor = *uint256.NewInt(1_000_000_000_000_000_000)
	// RescaleFloor is RESCALE_FLOOR = RAY / SCALE_STEP.
	RescaleFloor = *uint256.MustFromDecimal("1000000000000000000000")
	// ScaleStep is SCALE_STEP = 1e6.
	ScaleStep = *uint256.NewInt(1_000_000)
)

// The occupancy tags of a sub-bucket's version leg.
const (
	SlotOpen    uint8 = 1 // SLOT_OPEN
	SlotDrained uint8 = 2 // SLOT_DRAINED
	SlotPot     uint8 = 4 // SLOT_POT
	SlotFresh   uint8 = 8 // SLOT_FRESH
)

// Normalize is the norm an object of `shares` registers on a bucket at factor entryFactor: shares·RAY/entryFactor,
// rounded down.
//
// port of UniPoolPairExecMath._normalize.
func Normalize(shares, entryFactor *uint256.Int) uint256.Int {
	return fixedpoint.FullMulDiv(shares, fixedpoint.RAY, entryFactor)
}

// BucketResting is a bucket's resting quantity: normShares·remainingFactor/RAY, rounded down.
//
// port of UniPoolPairExecMath._bucketResting.
func BucketResting(normShares, remainingFactor *uint256.Int) uint256.Int {
	return fixedpoint.FullMulDiv(normShares, remainingFactor, fixedpoint.RAY)
}

// ApplyFill is a fill consuming `consume` of a bucket's `resting`: (0, true) when it consumes it all, else the
// factor remainingFactor·(resting − consume)/resting rounded down, fully consumed when that rounds to zero.
//
// port of UniPoolPairExecMath._applyFill.
func ApplyFill(remainingFactor, resting, consume *uint256.Int) (newFactor uint256.Int, fullyConsumed bool) {
	if !consume.Lt(resting) {
		// fully consumed: the caller bumps the tick version
		return newFactor, true
	}
	left := fixedpoint.Sub(resting, consume)
	newFactor = fixedpoint.FullMulDiv(remainingFactor, &left, resting)
	if newFactor.IsZero() {
		// a remainder rounding to a zero factor mass-closes
		fullyConsumed = true
	}
	return newFactor, fullyConsumed
}

// ResidualKeep is the smallest residual whose post-fill factor stays at or above floorFactor:
// resting·floorFactor/remainingFactor, rounded up.
//
// port of UniPoolPairExecMath._residualKeep.
func ResidualKeep(floorFactor, remainingFactor, resting *uint256.Int) uint256.Int {
	return fixedpoint.FullMulDivUp(resting, floorFactor, remainingFactor)
}
