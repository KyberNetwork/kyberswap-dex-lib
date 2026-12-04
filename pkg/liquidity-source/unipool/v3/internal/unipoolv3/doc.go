// Package unipoolv3 is the simulator of a UniPool v3 pair's swap, for integrators that price routes off chain (an
// aggregator's pool simulator). Its goal is exactness: for a pair state read at a block and a swap mined at a
// timestamp, SwapExactIn returns the output the real pair.swapWithHint delivers to the wei, refuses exactly the swaps
// it reverts with the same error, and leaves the state the chain leaves, field for field, so a second swap of the
// same transaction is exact too.
//
// What it holds today: State, and the libraries below the swap's commit (the curve, fees and band, walls, preamble,
// with their fixed-point, tick and exec math). The commit and the anchor walk are not ported yet, so SwapExactIn
// refuses every swap (see SwapExactIn): no output is ever estimated.
//
// It is pinned to one deployed implementation (ImplementationCodehash): a beacon upgrade is a new version of this
// package, proved again on the reference cases. A state read from a pair running another implementation must not
// be simulated with it.
//
// The package is pure Go over github.com/holiman/uint256: no RPC, no clock, no global mutable state, no
// randomness. Reading a pair's state is the tracker's job; State is what it reads.
//
// Layout:
//
//	unipoolv3             the pair: state, the swap entry, and the storage-bound libraries, one file per
//	                      Solidity library (fees.go ← UniPoolPairFees, sweep.go ← UniPoolPairSweep, …)
//	unipoolv3/curve       CryptoSwapMath, the A/gamma ramp and EffectiveState: the pure curve math
//	unipoolv3/fixedpoint  solady FixedPointMathLib/SafeCastLib, MathUtils, checked arithmetic
//	unipoolv3/revert      the revert model: contract errors by name and selector, Throw/Recover
package unipoolv3
