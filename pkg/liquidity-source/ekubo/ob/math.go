package ekuboob

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"

	ekubomath "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ekubo/v3/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// IsValidLevel reports whether level is within [MinLevel, MaxLevel].
func IsValidLevel(level int32) bool {
	return level >= MinLevel && level <= MaxLevel
}

// LevelToPriceX128 ports src/math/levels.sol#levelToPriceX128:
// priceX128 = floor(tickToSqrtRatio(level * 100).toFixed()^2 / 2^128).
func LevelToPriceX128(level int32) (uint256.Int, error) {
	if !IsValidLevel(level) {
		return uint256.Int{}, ErrInvalidLevel
	}
	sqrtRatio := ekubomath.ToSqrtRatio(level * LevelTickSpacing)
	// sqrtRatio < 2^192, so sqrtRatio^2 < 2^384 and hi < 2^128.
	hi, lo := big256.Mul512(sqrtRatio, sqrtRatio)
	hi.Lsh(&hi, 128)
	lo.Rsh(&lo, 128)
	hi.Or(&hi, &lo)
	return hi, nil
}

// MulPriceX128Down ports src/math/levels.sol#mulPriceX128Down: floor(amount * priceX128 / 2^128).
// Caller guarantees amount < 2^128 (resting level depth < 2^113 and take amount < 2^127).
func MulPriceX128Down(amount, priceX128 *uint256.Int) uint256.Int {
	hi, lo := big256.Mul512(amount, priceX128)
	hi.Lsh(&hi, 128)
	lo.Rsh(&lo, 128)
	hi.Or(&hi, &lo)
	return hi
}

// MulPriceX128Up ports src/math/levels.sol#mulPriceX128Up: ceil(amount * priceX128 / 2^128).
// Caller guarantees amount < 2^128 (resting level depth < 2^113 and take amount < 2^127).
func MulPriceX128Up(amount, priceX128 *uint256.Int) uint256.Int {
	hi, lo := big256.Mul512(amount, priceX128)
	hasRem := lo[0] != 0 || lo[1] != 0
	hi.Lsh(&hi, 128)
	lo.Rsh(&lo, 128)
	hi.Or(&hi, &lo)
	if hasRem {
		hi.AddUint64(&hi, 1)
	}
	return hi
}

// DivPriceX128Down ports src/math/levels.sol#divPriceX128Down: floor(amount * 2^128 / priceX128).
// On-chain specifiedRemaining is bounded by int128.max (< 2^127), so amount << 128 fits in 256 bits.
func DivPriceX128Down(amount, priceX128 *uint256.Int) uint256.Int {
	if priceX128.IsZero() {
		return uint256.Int{}
	}
	var res uint256.Int
	if amount.BitLen() <= 128 {
		res.Lsh(amount, 128)
		res.Div(&res, priceX128)
		return res
	}
	big256.MulDivDown(&res, amount, big256.U2Pow128, priceX128)
	return res
}

// MinCostForOne ports (priceX128 >> 128) + (priceX128 << 128 == 0 ? 0 : 1) in LimitOrders.sol#_take,
// i.e. ceil(priceX128 / 2^128), the minimum input needed to buy 1 unit of output at priceX128.
func MinCostForOne(priceX128 *uint256.Int) uint256.Int {
	var res uint256.Int
	res.Rsh(priceX128, 128)
	if priceX128[0] != 0 || priceX128[1] != 0 {
		res.AddUint64(&res, 1)
	}
	return res
}

// bitmapWord is the index of the bitmap word holding level, never negative.
func bitmapWord(level int32) int32 { return (level + LevelIndexOffset) >> 8 }

// BitmapWordsSpanned counts the extra 256-level bitmap words spanned between startLevel and limitLevel.
func BitmapWordsSpanned(startLevel, limitLevel int32) uint32 {
	startWord, limitWord := bitmapWord(startLevel), bitmapWord(limitLevel)
	if startWord >= limitWord {
		return uint32(startWord - limitWord)
	}
	return uint32(limitWord - startWord)
}

// EstimateTakeGas computes the gas cost of a single LimitOrders take hop, combining Ekubo's route
// base cost, cold LimitOrders contract access, and the LimitOrdersGasTest.json forward execution model.
// filledLevels counts every level filled, the last one included when it is left with depth, and clearedWords the
// bitmap words that lose at least one level.
func EstimateTakeGas(filledLevels, clearedWords, extraBitmapWords uint32) int64 {
	gas := BaseGasCost + ColdLimitOrdersAccessGas + BaseTakeForwardGas
	if filledLevels > 1 {
		gas += int64(filledLevels-1) * ExtraLevelGas
	}
	gas += int64(clearedWords) * ClearedBitmapWordGas
	gas += int64(extraBitmapWords) * ExtraBitmapWordGas
	return gas
}

// BookPoolAddress returns the deterministic 32-byte pool identifier keccak256(abi.encode(limitOrders, token0, token1))
// as a lowercase 0x-prefixed hex string, matching Ekubo's limit_order_book_node_id in evm-quoter-service.
func BookPoolAddress(limitOrders, token0, token1 common.Address) string {
	var encoded [96]byte
	copy(encoded[12:32], limitOrders[:])
	copy(encoded[44:64], token0[:])
	copy(encoded[76:96], token1[:])
	hash := crypto.Keccak256(encoded[:])
	return hexutil.Encode(hash)
}
