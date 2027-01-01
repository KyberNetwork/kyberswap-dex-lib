// Package curve ports the pair's Curve V2 (twocrypto-ng) math: CryptoSwapMath, UniPoolPairEffectiveState's
// price-to-reserves reconstruction, and the pure part of UniPoolPairPriceEma and UniPoolPairRamp. A stored D passed in
// (TryGetDVerified's candidate, SolveDAndSpot's, CurrentAGammaAndD's checkpoint) changes the answer as it does on chain.
package curve
