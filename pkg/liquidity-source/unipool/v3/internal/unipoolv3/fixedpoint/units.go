package fixedpoint

import "github.com/holiman/uint256"

// The shared fixed-point units of UniPoolConstants, transcribed. Read only:
// never pass one as the receiver of a uint256 operation.
var (
	// WAD is 1e18, the fixed-point one of the curve, price and LP math.
	WAD = uint256.MustFromDecimal("1000000000000000000")
	// RAY is 1e27, the one of interest multipliers, supply indices and rates.
	RAY = uint256.MustFromDecimal("1000000000000000000000000000")
	// BPS is 1e4, the basis-point divisor.
	BPS = uint256.NewInt(10_000)
	// BPSToRAY is RAY / BPS = 1e23.
	BPSToRAY = uint256.MustFromDecimal("100000000000000000000000")
	// PIPS is 1e6, the divisor of every fee.
	PIPS = uint256.NewInt(1_000_000)
	// BPSToPIPS is PIPS / BPS = 100.
	BPSToPIPS = uint256.NewInt(100)
	// AccScale is 1e39, the reward-debt accumulators' scale.
	AccScale = uint256.MustFromDecimal("1000000000000000000000000000000000000000")
	// CutFractionScale is 1e21, the protocol interest cut remainder's scale.
	CutFractionScale = uint256.MustFromDecimal("1000000000000000000000")
	// MinScaledDebt is 1e3.
	MinScaledDebt = uint256.NewInt(1_000)
	// MinCollateralRawUnits is 1e3.
	MinCollateralRawUnits = uint256.NewInt(1_000)
)
