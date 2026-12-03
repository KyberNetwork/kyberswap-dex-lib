package revert

// Every revert the swap path of the pinned implementation can raise, named exactly as the contract names it.
// Selectors are keccak256 of the signature (`cast sig`), checked against the deployed pair's revert data.
// A swap case expects one of these, by selector; a port raising a different one is a mismatch even when both
// refuse the swap, because a different error means a different decision path.
var (
	// IUniPoolPairCore errors (IUniPoolPairCore).

	// ErrUniPoolPairPaused is UniPoolPairPaused(uint64 flag): the swap's pause bit is set (Args: the flag).
	ErrUniPoolPairPaused = &Error{Name: "UniPoolPairPaused", Selector: [4]byte{0xa0, 0x21, 0x5c, 0xc1}}
	// ErrUniPoolPairInvalidAmount is UniPoolPairInvalidAmount(): a zero input.
	ErrUniPoolPairInvalidAmount = &Error{Name: "UniPoolPairInvalidAmount", Selector: [4]byte{0x04, 0x7d, 0x07, 0x74}}
	// ErrUniPoolPairInvalidTo is UniPoolPairInvalidTo(): a zero recipient.
	ErrUniPoolPairInvalidTo = &Error{Name: "UniPoolPairInvalidTo", Selector: [4]byte{0x36, 0x7a, 0xf6, 0xd2}}
	// ErrUniPoolPairLiquidationParked is UniPoolPairLiquidationParked(): the preamble left the OUT side parked.
	ErrUniPoolPairLiquidationParked = &Error{Name: "UniPoolPairLiquidationParked", Selector: [4]byte{0x3c, 0x95, 0x3a, 0xd4}}
	// ErrUniPoolPairLiquidationUnpriceable is UniPoolPairLiquidationUnpriceable().
	ErrUniPoolPairLiquidationUnpriceable = &Error{Name: "UniPoolPairLiquidationUnpriceable", Selector: [4]byte{0x29, 0x54, 0x3b, 0xad}}
	// ErrUniPoolPairFeeExceedsMax is UniPoolPairFeeExceedsMax(): the resolved total fee reaches 100 %.
	ErrUniPoolPairFeeExceedsMax = &Error{Name: "UniPoolPairFeeExceedsMax", Selector: [4]byte{0x3f, 0x0d, 0x9d, 0xa5}}
	// ErrUniPoolPairInsufficientOutput is UniPoolPairInsufficientOutput(): a zero output, or one under the floor.
	ErrUniPoolPairInsufficientOutput = &Error{Name: "UniPoolPairInsufficientOutput", Selector: [4]byte{0xf6, 0x74, 0x7d, 0x88}}
	// ErrUniPoolPairInsufficientSwapLiquidity is UniPoolPairInsufficientSwapLiquidity().
	ErrUniPoolPairInsufficientSwapLiquidity = &Error{Name: "UniPoolPairInsufficientSwapLiquidity", Selector: [4]byte{0xdc, 0xa9, 0xe9, 0x34}}
	// ErrUniPoolPairInsufficientLiquidity is UniPoolPairInsufficientLiquidity(): a fill's advance past its ceiling.
	ErrUniPoolPairInsufficientLiquidity = &Error{Name: "UniPoolPairInsufficientLiquidity", Selector: [4]byte{0x81, 0x5e, 0xb9, 0xb9}}
	// ErrUniPoolPairCollateralReserveOverflow is UniPoolPairCollateralReserveOverflow(): the fold domain bound.
	ErrUniPoolPairCollateralReserveOverflow = &Error{Name: "UniPoolPairCollateralReserveOverflow", Selector: [4]byte{0x40, 0xe4, 0x15, 0xb7}}
	// ErrUniPoolPairFeeCommitUnpriceable is UniPoolPairFeeCommitUnpriceable(): a wall harvest's fee leaves the domain.
	ErrUniPoolPairFeeCommitUnpriceable = &Error{Name: "UniPoolPairFeeCommitUnpriceable", Selector: [4]byte{0xdb, 0xfe, 0x6c, 0x13}}
	// ErrUniPoolPairExcessiveSpread is UniPoolPairExcessiveSpread(): the committed spot past the lagged anchor.
	ErrUniPoolPairExcessiveSpread = &Error{Name: "UniPoolPairExcessiveSpread", Selector: [4]byte{0xdf, 0xde, 0x5b, 0x3e}}
	// ErrUniPoolPairVirtualPriceDecreased is UniPoolPairVirtualPriceDecreased().
	ErrUniPoolPairVirtualPriceDecreased = &Error{Name: "UniPoolPairVirtualPriceDecreased", Selector: [4]byte{0x89, 0x5e, 0x04, 0x06}}
	// ErrUniPoolPairInsufficientInput is UniPoolPairInsufficientInput(): the pair did not receive exactly amountIn.
	ErrUniPoolPairInsufficientInput = &Error{Name: "UniPoolPairInsufficientInput", Selector: [4]byte{0x9a, 0x26, 0x0b, 0x26}}
	// ErrUniPoolPairStateBorrowedExceedsMax is UniPoolPairStateBorrowedExceedsMax().
	ErrUniPoolPairStateBorrowedExceedsMax = &Error{Name: "UniPoolPairStateBorrowedExceedsMax", Selector: [4]byte{0x31, 0xca, 0x6a, 0x9c}}
	// ErrUniPoolPairLentCapacityExceeded is UniPoolPairLentCapacityExceeded().
	ErrUniPoolPairLentCapacityExceeded = &Error{Name: "UniPoolPairLentCapacityExceeded", Selector: [4]byte{0xe6, 0x09, 0xd0, 0xb3}}
	// ErrUniPoolPairCollateralOverflow is UniPoolPairCollateralOverflow().
	ErrUniPoolPairCollateralOverflow = &Error{Name: "UniPoolPairCollateralOverflow", Selector: [4]byte{0x20, 0x86, 0x12, 0xb4}}

	// CryptoSwapMath errors (CryptoSwapMath).

	// ErrCryptoSwapConvergence is CryptoSwapConvergence(): a Newton solve did not settle within its cap.
	ErrCryptoSwapConvergence = &Error{Name: "CryptoSwapConvergence", Selector: [4]byte{0x4c, 0xc6, 0xd6, 0x13}}
	// ErrCryptoSwapInvalidInput is CryptoSwapInvalidInput(): inputs outside the curve's safe domain.
	ErrCryptoSwapInvalidInput = &Error{Name: "CryptoSwapInvalidInput", Selector: [4]byte{0x06, 0xad, 0xd2, 0xea}}
	// ErrCryptoSwapInvalidCoin is CryptoSwapInvalidCoin().
	ErrCryptoSwapInvalidCoin = &Error{Name: "CryptoSwapInvalidCoin", Selector: [4]byte{0x96, 0x4b, 0x59, 0x4a}}
	// ErrCryptoSwapInvalidSolve is CryptoSwapInvalidSolve(): a solve inconsistent with the reserves.
	ErrCryptoSwapInvalidSolve = &Error{Name: "CryptoSwapInvalidSolve", Selector: [4]byte{0xec, 0xd9, 0xa8, 0xdf}}

	// TickMath errors (TickMath).

	// ErrTickMathInvalidTick is TickMathInvalidTick().
	ErrTickMathInvalidTick = &Error{Name: "TickMathInvalidTick", Selector: [4]byte{0x14, 0x01, 0x0a, 0xc3}}
	// ErrTickMathInvalidPrice is TickMathInvalidPrice().
	ErrTickMathInvalidPrice = &Error{Name: "TickMathInvalidPrice", Selector: [4]byte{0xf9, 0x14, 0xd3, 0x2c}}
	// ErrTickMathInvalidGrid is TickMathInvalidGrid().
	ErrTickMathInvalidGrid = &Error{Name: "TickMathInvalidGrid", Selector: [4]byte{0xb4, 0xa8, 0x30, 0x84}}

	// solady 0.1.17 errors.

	// ErrFullMulDivFailed is FixedPointMathLib.FullMulDivFailed(): a 512-bit quotient past 2^256, or d == 0.
	ErrFullMulDivFailed = &Error{Name: "FullMulDivFailed", Selector: [4]byte{0xae, 0x47, 0xf7, 0x02}}
	// ErrMulDivFailed is FixedPointMathLib.MulDivFailed(): x·y past 2^256, or d == 0.
	ErrMulDivFailed = &Error{Name: "MulDivFailed", Selector: [4]byte{0xad, 0x25, 0x1c, 0x27}}
	// ErrDivFailed is FixedPointMathLib.DivFailed(): a division by zero.
	ErrDivFailed = &Error{Name: "DivFailed", Selector: [4]byte{0x65, 0x24, 0x4e, 0x4e}}
	// ErrExpOverflow is FixedPointMathLib.ExpOverflow().
	ErrExpOverflow = &Error{Name: "ExpOverflow", Selector: [4]byte{0xa3, 0x7b, 0xfe, 0xc9}}
	// ErrLnWadUndefined is FixedPointMathLib.LnWadUndefined().
	ErrLnWadUndefined = &Error{Name: "LnWadUndefined", Selector: [4]byte{0x16, 0x15, 0xe6, 0x38}}
	// ErrSafeCastOverflow is SafeCastLib.Overflow().
	ErrSafeCastOverflow = &Error{Name: "Overflow", Selector: [4]byte{0x35, 0x27, 0x8d, 0x12}}
)
