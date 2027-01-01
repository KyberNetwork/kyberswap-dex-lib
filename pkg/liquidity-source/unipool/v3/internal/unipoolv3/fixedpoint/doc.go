// Package fixedpoint ports the arithmetic the pair calls outside its own libraries: solady 0.1.17's FixedPointMathLib and
// SafeCastLib, MathUtils, and Solidity 0.8's checked operators. Operands are read only, results are returned by value, and
// a signed value is a uint256.Int holding its two's-complement word.
package fixedpoint
