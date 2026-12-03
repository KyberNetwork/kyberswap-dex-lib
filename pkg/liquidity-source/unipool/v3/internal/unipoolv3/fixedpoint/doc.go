// Package fixedpoint is the exact port of the arithmetic the UniPool v3 swap path calls outside its own
// libraries: solady 0.1.17's FixedPointMathLib and SafeCastLib, the pair's MathUtils, and Solidity 0.8's checked
// operators. Every function returns, rounds and reverts as its Solidity counterpart does, to the wei and to the
// error; a revert is a revert.Throw with the counterpart's own error (FullMulDivFailed, MulDivFailed, DivFailed,
// ExpOverflow, LnWadUndefined, SafeCastLib's Overflow, Panic(0x11), Panic(0x12)).
//
// The surface, each against its source in solady 0.1.17 (src/utils/) and MathUtils:
//
//	FullMulDiv, FullMulDivUp         FixedPointMathLib.fullMulDiv/fullMulDivUp: 512-bit product
//	MulDiv, MulDivUp                 FixedPointMathLib.mulDiv/mulDivUp: 256-bit product, MulDivFailed
//	DivUp                            FixedPointMathLib.divUp
//	ZeroFloorSub                     FixedPointMathLib.zeroFloorSub
//	SaturatingAdd/Sub/Mul            FixedPointMathLib.saturating*
//	Sqrt, SqrtWad, Cbrt, CbrtWad     FixedPointMathLib.sqrt/sqrtWad/cbrt/cbrtWad
//	Log2                             FixedPointMathLib.log2
//	ExpWad, LnWad                    FixedPointMathLib.expWad/lnWad, int256 in two's complement
//	Min, Max, Dist                   FixedPointMathLib.min/max/dist, unsigned and signed
//	ToUint*, ToInt256, ToInt128      SafeCastLib (Overflow())
//	MathFullMulDiv, MulDivChecked,   MathUtils.fullMulDiv/mulDivChecked/mulDivUnchecked/rawSub
//	MulDivUnchecked, RawSub128
//	Add, Sub, Mul, Div, Mod          Solidity 0.8 checked uint256 arithmetic: Panic(0x11) / Panic(0x12)
//	AddU, SubU, MulU, DivU           the same with a small constant right operand
//	SAdd, SSub, SMul, SDiv, Neg      the same on int256 held as a uint256.Int two's-complement word
//	SDivRaw, FullMul                 the EVM's sdiv, and the 512-bit [hi lo] product of an assembly block
//
// Proof: every function above with a Solidity counterpart answers the unit vectors of
// FixedPointMathLib, SafeCastLib and MathUtils (TestUnitVectors), computed by the
// pinned sources compiled by forge and run on an Ethereum node; the checked operators, which have no library to
// call, are held to the language's definition on math/big (checked_test.go).
//
// Conventions shared by every package of the SDK:
//   - operands are *uint256.Int, read only and never retained; results are returned by value (stack, no heap);
//   - a signed Solidity value (int24 aside, an int32) is a uint256.Int holding its two's-complement EVM word;
//   - no package-level state is ever written: the uint256 constants are read-only by contract;
//   - never MulMod against 2^256-1 for a high word (AGENTS.md of kyberswap-dex-lib): the 512-bit product is a
//     128-bit split or uint256.MulDivOverflow, and a rounding-up remainder is (x*y mod 2^256) - (q*d mod 2^256),
//     exact because the true remainder is below d.
package fixedpoint
