package curve

import "github.com/holiman/uint256"

// The curve's safe domain, transcribed from CryptoSwapConstants. Read only:
// never pass one as the receiver of a uint256 operation.
var (
	// AMultiplier is the factor A is pre-multiplied by: ann = A·4·AMultiplier.
	AMultiplier = uint256.NewInt(10_000)
	// MinA is the minimum ann, 4·AMultiplier/10.
	MinA = uint256.NewInt(4_000)
	// MaxA is the maximum ann, 4·AMultiplier·10_000.
	MaxA = uint256.NewInt(400_000_000)
	// MinGamma is the minimum gamma, 1e10.
	MinGamma = uint256.NewInt(10_000_000_000)
	// MaxGammaSmall is the gamma above which get_y's drift limit tightens, 2e16.
	MaxGammaSmall = uint256.NewInt(20_000_000_000_000_000)
	// MaxGamma is the maximum gamma, 2e17.
	MaxGamma = uint256.NewInt(200_000_000_000_000_000)
	// MinD is the minimum invariant, 1e17.
	MinD = uint256.NewInt(100_000_000_000_000_000)
	// MaxD is the maximum invariant, 1e33.
	MaxD = uint256.MustFromDecimal("1000000000000000000000000000000000")
	// MinX is the minimum largest balance, 1e9.
	MinX = uint256.NewInt(1_000_000_000)
	// MaxX is the maximum largest balance, 1e33.
	MaxX = uint256.MustFromDecimal("1000000000000000000000000000000000")
	// MinXRatio is the minimum balance ratio x_small·WAD/x_large, 1e14.
	MinXRatio = uint256.NewInt(100_000_000_000_000)
	// MaxFeeGamma is the maximum dynamic-fee fee_gamma, 1e18.
	MaxFeeGamma = uint256.NewInt(1_000_000_000_000_000_000)
)

const (
	// MaxIter is the Newton iteration cap of every cold solve.
	MaxIter = 255
	// SeededMaxIter is the iteration cap of a warm-seeded attempt.
	SeededMaxIter = 16
)

// State is CryptoSwapMath.CurveState: a 2-coin curve in raw token units plus its
// parameters. D is the cached invariant; the legs that must price on a fresh one re-solve it.
type State struct {
	Ann        uint256.Int // A·4·AMultiplier
	Gamma      uint256.Int // WAD
	PriceScale uint256.Int // coin 0 per coin 1, WAD
	D          uint256.Int // WAD value unit
	Precision0 uint256.Int // 10^(18 − decimals0)
	Precision1 uint256.Int // 10^(18 − decimals1)
	Reserve0   uint256.Int // raw units
	Reserve1   uint256.Int // raw units
}

// Bracket is UniPoolPairEffectiveState.Bracket: the reconstruction root-find's
// moving [lo, hi] on x0, with its endpoint prices, secant weights and get_y seeds.
type Bracket struct {
	Lo, Hi   uint256.Int
	PLo, PHi uint256.Int
	FLo, FHi uint256.Int
	Side     uint64 // 0 none, 1 lo, 2 hi
	YLo, YHi uint256.Int
}

// Priceability is UniPoolPairPriceEma.Priceability: how a solve of the curve's balances classified them.
type Priceability uint8

const (
	// Priced: D solved inside the domain, the spot is defined.
	Priced Priceability = iota
	// OutOfRatio: relative balance geometry outside the solve's acceptance (a drain, with an orientation).
	OutOfRatio
	// OutOfBounds: absolute scale outside [MinX, MaxX] or [MinD, MaxD] (no drain orientation).
	OutOfBounds
)

// Ramp is the A/gamma ramp window as UniPoolPairRamp._currentAGamma reads it.
type Ramp struct {
	InitialAnn, InitialGamma, InitialTime uint64
	FutureAnn, FutureGamma, FutureTime    uint64
}
