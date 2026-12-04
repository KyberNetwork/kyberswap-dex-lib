package tickmath

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// TickAtPriceAdjusted is the tick of a liquidation price on a loan side whose interest multiplier is
// interestMultiplier: maxTick above MAX_PRICE·RAY/M, minTick − 1 below the grid's lowest price once scaled back by M,
// else TickMath's tick of price·M/RAY (rounded up when roundUp). yieldAccumulator is ignored, as on chain.
//
// port of UniPoolPairTicks._calcTickAtPrice.
func TickAtPriceAdjusted(price, interestMultiplier, yieldAccumulator *uint256.Int, roundUp bool, g Grid) int32 {
	_ = yieldAccumulator // pinned to RAY on chain
	// if (price > TickMath.MAX_PRICE.fullMulDiv(RAY, interestMultiplier)) return TickMath._maxTick(grid)
	ceiling := fixedpoint.FullMulDiv(&MaxPrice, fixedpoint.RAY, interestMultiplier)
	if price.Gt(&ceiling) {
		return MaxTick(g)
	}
	var unadjustedPrice uint256.Int
	if roundUp {
		unadjustedPrice = fixedpoint.FullMulDivUp(price, interestMultiplier, fixedpoint.RAY)
	} else {
		unadjustedPrice = fixedpoint.FullMulDiv(price, interestMultiplier, fixedpoint.RAY)
	}
	minPrice := MinPrice(g)
	if unadjustedPrice.Lt(&minPrice) {
		// TickMath._minTick(grid) - 1, a checked int24 subtraction
		return subInt24(MinTick(g), 1)
	}
	return TickAtPrice(&unadjustedPrice, roundUp, g)
}

// BitmapIndex is a tick's index in a UniPoolBitmap, range-inverted: (0x807fff − tick) mod 2^24, strictly
// decreasing on [−8 355 840, 8 388 607], so a rising walk of ticks runs down the indices.
//
// port of UniPoolPairUtils._calcBitmapIndex: `and(sub(0x807fff, tick), 0xffffff)`; the
// mask keeps the low 24 bits, which the 64-bit difference holds as the 256-bit one does.
func BitmapIndex(tick int32) uint64 {
	return uint64(0x807fff-int64(tick)) & 0xffffff
}

// TickFromIndex is the tick of a bitmap index, BitmapIndex's inverse: `sub(0x807fff, bitmapIndex)` read as the
// int24 the function returns (its low 24 bits, sign-extended). Only the index's low 24 bits reach the result, so
// a uint64 carries every index the uint256 parameter can.
//
// port of UniPoolPairUtils._calcTickFromIndex.
func TickFromIndex(index uint64) int32 {
	return signExtend24((0x807fff - index) & 0xffffff)
}
