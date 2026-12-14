package revert

// The reverts of the pair's swap, named as its contracts and their solady libraries name them.
var (
	ErrUniPoolPairInvalidAmount             = &Error{Name: "UniPoolPairInvalidAmount"}     // a zero input
	ErrUniPoolPairLiquidationParked         = &Error{Name: "UniPoolPairLiquidationParked"} // the preamble left the OUT side parked
	ErrUniPoolPairLiquidationUnpriceable    = &Error{Name: "UniPoolPairLiquidationUnpriceable"}
	ErrUniPoolPairFeeExceedsMax             = &Error{Name: "UniPoolPairFeeExceedsMax"}      // the resolved total fee reaches 100 %
	ErrUniPoolPairInsufficientOutput        = &Error{Name: "UniPoolPairInsufficientOutput"} // a zero output, or one under the floor
	ErrUniPoolPairInsufficientSwapLiquidity = &Error{Name: "UniPoolPairInsufficientSwapLiquidity"}
	ErrUniPoolPairCollateralReserveOverflow = &Error{Name: "UniPoolPairCollateralReserveOverflow"} // the fold domain bound
	ErrUniPoolPairFeeCommitUnpriceable      = &Error{Name: "UniPoolPairFeeCommitUnpriceable"}      // a wall harvest's fee leaves the domain
	ErrUniPoolPairExcessiveSpread           = &Error{Name: "UniPoolPairExcessiveSpread"}           // the committed spot past the lagged anchor
	ErrUniPoolPairVirtualPriceDecreased     = &Error{Name: "UniPoolPairVirtualPriceDecreased"}
	ErrCryptoSwapConvergence                = &Error{Name: "CryptoSwapConvergence"}  // a Newton solve did not settle within its cap
	ErrCryptoSwapInvalidInput               = &Error{Name: "CryptoSwapInvalidInput"} // inputs outside the curve's safe domain
	ErrCryptoSwapInvalidCoin                = &Error{Name: "CryptoSwapInvalidCoin"}
	ErrTickMathInvalidTick                  = &Error{Name: "TickMathInvalidTick"}
	ErrTickMathInvalidPrice                 = &Error{Name: "TickMathInvalidPrice"}
	ErrFullMulDivFailed                     = &Error{Name: "FullMulDivFailed"} // a 512-bit quotient past 2^256, or d == 0
	ErrMulDivFailed                         = &Error{Name: "MulDivFailed"}     // x·y past 2^256, or d == 0
	ErrDivFailed                            = &Error{Name: "DivFailed"}        // a division by zero
	ErrExpOverflow                          = &Error{Name: "ExpOverflow"}
	ErrLnWadUndefined                       = &Error{Name: "LnWadUndefined"}
	ErrSafeCastOverflow                     = &Error{Name: "Overflow"}
	ErrOutputNotHeld                        = &Error{Name: "OutputNotHeld"} // the output token's refusal, under the token's own error
)
