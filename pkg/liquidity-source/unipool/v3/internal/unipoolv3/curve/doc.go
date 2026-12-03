// Package curve is the exact port of UniPool v3's Curve V2 ("cryptoswap", twocrypto-ng) math: the invariant and
// balance solvers of CryptoSwapMath (Cardano-seeded Newton, the acceptance windows, the verified reuse of a stored
// D), the spot price, the exact-in and exact-out legs, the dynamic fee rate, the A/gamma ramp interpolation and
// UniPoolPairEffectiveState's price-to-reserves reconstruction (the fast tier, then the bisection tier).
//
// Every function names its Solidity counterpart in the deployed implementation. It reads no pair storage: the pair-bound callers (the band, the sweep, the repeg) pass
// the values in.
//
// Files, one per Solidity source:
//
//	cryptoswap.go           CryptoSwapMath: D and y solvers, Cardano seed, get_p, fees, exact-in legs, value units
//	cryptoswap_dx.go        CryptoSwapMath: the exact-out search (tryGetDx: get_dx seed, gallop, bisection)
//	cryptoswap_verified.go  CryptoSwapMath: the stored-D reuse (_tryGetDVerified, _dWithin, _yWithin, _rootResidual)
//	effective_state.go      UniPoolPairEffectiveState whole (bracket is BracketOf: Bracket is the struct)
//	basis.go                UniPoolPairPriceEma's pure part: execution basis, walk end, solve classification
//	ramp.go                 UniPoolPairRamp's pure core; its storage reads are the Checkpoint and
//	                        CommittedReserves parameters (currentAGammaAndD() fills them from the state)
//
// Every result depends only on the arguments: a stored D (TryGetDVerified's candidate, SolveDAndSpot's
// dCandidate, CurrentAGammaAndD's checkpoint) changes the answer exactly as it does on chain, which is why the
// caller must pass the checkpoint the state holds.
//
// Proof: TestUnitVectors answers the unit vectors of CryptoSwapMath, UniPoolPairEffectiveState,
// UniPoolPairPriceEma and UniPoolPairRamp: the deployed libraries' public functions called
// at a pinned block, the internal ones through a harness compiling the deployed sources.
package curve
