// Package tickmath is the exact port of UniPool v3's tick grid math: TickMath (price ↔ tick on a pair's grid,
// `price = e^(tick·lnBase)`), the interest-adjusted price → tick of UniPoolPairTicks, the tick id that keys an
// exec or loan bucket, and the inverted tick ↔ bitmap index map of UniPoolPairUtils.
//
// Every function names its Solidity counterpart
// in the deployed implementation, and keeps its operation order, its checks and its reverts
// (TickMathInvalidTick, TickMathInvalidPrice, solady's ExpOverflow/LnWadUndefined/FullMulDivFailed/DivFailed,
// Panic(0x11) on a checked int24 step, Panic(0x12) on a signed division by zero). It reads no pair storage: the
// grid is a value (Grid, the packed TickGrid unpacked).
//
// Files, one per Solidity source:
//
//	tickmath.go  TickMath: the grid's fields, _minPrice, _calcPriceAtTick, _calcTickAtPrice, _expAt
//	ticks.go     UniPoolPairTicks._calcTickAtPrice (interest-adjusted), _calcTickId;
//	             UniPoolPairUtils._calcBitmapIndex, _calcTickFromIndex
//
// Proof: the unit vectors of {TickMath,UniPoolPairTicks,UniPoolPairUtils}
// (TestUnitVectors), computed by the pinned sources compiled by forge.
package tickmath
