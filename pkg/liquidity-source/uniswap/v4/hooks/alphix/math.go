package alphix

import (
	"github.com/KyberNetwork/uniswapv3-sdk-uint256/constants"
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Q96 is 2^96, used in fixed-point sqrt price math.
var Q96 = new(uint256.Int).Lsh(big256.U1, 96)

// getLiquidityForAmounts computes the maximum liquidity that can be minted
// at [sqrtPriceLower, sqrtPriceUpper] given available amounts.
// This mirrors Uniswap's LiquidityAmounts.getLiquidityForAmounts.
func getLiquidityForAmounts(
	sqrtPriceX96, sqrtPriceLowerX96, sqrtPriceUpperX96 *uint256.Int,
	amount0, amount1 *uint256.Int,
) *uint256.Int {
	if sqrtPriceLowerX96.Cmp(sqrtPriceUpperX96) >= 0 {
		return big256.U0
	}

	if sqrtPriceX96.Cmp(sqrtPriceLowerX96) <= 0 {
		return getLiquidityForAmount0(sqrtPriceLowerX96, sqrtPriceUpperX96, amount0)
	}
	if sqrtPriceX96.Cmp(sqrtPriceUpperX96) >= 0 {
		return getLiquidityForAmount1(sqrtPriceLowerX96, sqrtPriceUpperX96, amount1)
	}
	// Both tokens — take the minimum
	liq0 := getLiquidityForAmount0(sqrtPriceX96, sqrtPriceUpperX96, amount0)
	liq1 := getLiquidityForAmount1(sqrtPriceLowerX96, sqrtPriceX96, amount1)
	if liq0.Cmp(liq1) < 0 {
		return liq0
	}
	return liq1
}

// getLiquidityForAmount0 computes liquidity from token0.
// L = amount0 * sqrtA * sqrtB / ((sqrtB - sqrtA) * Q96)
//
// The numerator reaches 576 bits, so split sqrtA*sqrtB = hi*Q96 + lo:
// floor(amount0*sqrtA*sqrtB / (diff*Q96)) = floor((amount0*hi + floor(amount0*lo/Q96)) / diff).
// A result over 256 bits gives 0.
func getLiquidityForAmount0(sqrtPriceAX96, sqrtPriceBX96, amount0 *uint256.Int) *uint256.Int {
	if sqrtPriceAX96.Cmp(sqrtPriceBX96) > 0 {
		sqrtPriceAX96, sqrtPriceBX96 = sqrtPriceBX96, sqrtPriceAX96
	}
	var diff, hi, lo, t, rem uint256.Int
	if diff.Sub(sqrtPriceBX96, sqrtPriceAX96).IsZero() {
		return big256.U0
	}

	hi.MulDivOverflow(sqrtPriceAX96, sqrtPriceBX96, Q96) // below 2^224
	lo.MulMod(sqrtPriceAX96, sqrtPriceBX96, Q96)
	liq, overflow := new(uint256.Int).MulDivOverflow(amount0, &hi, &diff)
	if overflow {
		return big256.U0
	}
	rem.MulMod(amount0, &hi, &diff)
	t.MulDivOverflow(amount0, &lo, Q96) // below amount0
	var tRem uint256.Int
	t.DivMod(&t, &diff, &tRem)
	rem.Add(&rem, &tRem) // both below diff < 2^160
	t.Add(&t, rem.Div(&rem, &diff))
	if _, overflow = liq.AddOverflow(liq, &t); overflow {
		return big256.U0
	}
	return liq
}

// getLiquidityForAmount1 computes liquidity from token1.
// L = amount1 * Q96 / (sqrtB - sqrtA)
func getLiquidityForAmount1(sqrtPriceAX96, sqrtPriceBX96, amount1 *uint256.Int) *uint256.Int {
	if sqrtPriceAX96.Cmp(sqrtPriceBX96) > 0 {
		sqrtPriceAX96, sqrtPriceBX96 = sqrtPriceBX96, sqrtPriceAX96
	}
	diff := new(uint256.Int).Sub(sqrtPriceBX96, sqrtPriceAX96)
	if diff.IsZero() {
		return big256.U0
	}
	numerator := new(uint256.Int).Mul(amount1, Q96)
	return numerator.Div(numerator, diff)
}

// computeJitSwap simulates a swap against the JIT concentrated liquidity position.
// Returns (deltaSpecified, deltaUnspecified) representing the portion of the swap
// that the JIT position fills.
//
// The V3 simulator handles the rest against non-rehypothecated tick liquidity.
func computeJitSwap(
	zeroForOne, exactIn bool,
	amountSpecified *uint256.Int,
	sqrtPriceX96, sqrtPriceLowerX96, sqrtPriceUpperX96 *uint256.Int,
	liquidity *uint256.Int,
	swapFee uniswapv4.FeeAmount,
) (deltaSpecified, deltaUnspecified, nextSqrtPriceX96 *uint256.Int) {
	// Determine the price limit for the JIT swap
	sqrtPriceTargetX96 := sqrtPriceLowerX96
	if !zeroForOne {
		sqrtPriceTargetX96 = sqrtPriceUpperX96
	}

	// If price is outside JIT range, JIT cannot contribute
	if zeroForOne && sqrtPriceX96.Cmp(sqrtPriceLowerX96) <= 0 {
		return big256.U0, big256.U0, sqrtPriceX96
	}
	if !zeroForOne && sqrtPriceX96.Cmp(sqrtPriceUpperX96) >= 0 {
		return big256.U0, big256.U0, sqrtPriceX96
	}

	// Convert amountSpecified to int256 for the V3 SDK
	// For exactIn: amountRemaining is positive
	// For exactOut: amountRemaining is negative
	amountRemainingI256 := big256.SInt256(amountSpecified)
	if !exactIn {
		amountRemainingI256.Neg(amountRemainingI256)
	}

	var sqrtPriceNextX96, amountIn, amountOut, feeAmount uint256.Int
	err := v3Utils.ComputeSwapStep(
		sqrtPriceX96,
		sqrtPriceTargetX96,
		liquidity,
		amountRemainingI256,
		constants.FeeAmount(swapFee),
		&sqrtPriceNextX96, &amountIn, &amountOut, &feeAmount,
	)
	if err != nil {
		return big256.U0, big256.U0, sqrtPriceX96
	}

	totalIn := amountIn.Add(&amountIn, &feeAmount)

	return totalIn, &amountOut, &sqrtPriceNextX96
}
