package ekuboob

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// tickMasks are the 27 Q128.128 precomputed constants from Ekubo's src/math/ticks.sol.
var tickMasks = [...]*uint256.Int{
	big256.New("340282196779882608775400081051345954875"),
	big256.New("340282026638911824551550055881712329744"),
	big256.New("340281686357225467326082729798982530761"),
	big256.New("340281005794873596573094710012989410072"),
	big256.New("340279644674253220331048947518555486588"),
	big256.New("340276922449345852680114346161748269428"),
	big256.New("340271478064864046934932689706268169160"),
	big256.New("340260589557227275536970734808027446368"),
	big256.New("340238813587222069206590352882444122789"),
	big256.New("340195265827972829906238800850533898084"),
	big256.New("340108187030021964395011332102514443192"),
	big256.New("339934096296338836553381438728885759063"),
	big256.New("339586182118148867994722769619739863337"),
	big256.New("338891421642114786711725022995822495130"),
	big256.New("337506162020136007223375792700736547955"),
	big256.New("334752606878476170032608184381010470119"),
	big256.New("329312708224965356314372077522414179198"),
	big256.New("318696677643769341895946499718036526719"),
	big256.New("298480268784467865547185399201474874621"),
	big256.New("261813363001402740542020888190605903085"),
	big256.New("201439286044552466954512953679502885114"),
	big256.New("119247395418425876229630149779831629514"),
	big256.New("41788651709309085859755118322591422179"),
	big256.New("5131889223303998677939799486543748348"),
	big256.New("77395391476111124436543048938586576"),
	big256.New("17603164912545197391926702422886"),
	big256.New("910630244353091011850553"),
}

// IsValidLevel reports whether level is within [MinLevel, MaxLevel].
func IsValidLevel(level int32) bool {
	return level >= MinLevel && level <= MaxLevel
}

// ToSqrtRatio ports Ekubo's tickToSqrtRatio(tick).toFixed() in Q64.128 without heap allocations.
func ToSqrtRatio(tick int32) uint256.Int {
	var ratio uint256.Int
	ratio.Set(big256.U2Pow128)

	var tickAbs uint32
	if tick < 0 {
		tickAbs = uint32(-tick)
	} else {
		tickAbs = uint32(tick)
	}

	for i, mask := range tickMasks {
		if tickAbs&(1<<i) != 0 {
			// ratio <= 2^128 and mask < 2^128, so ratio*mask < 2^256 never overflows.
			ratio.Mul(&ratio, mask)
			ratio.Rsh(&ratio, 128)
		}
	}

	if tick > 0 {
		ratio.Div(big256.UMax, &ratio)
	}

	if bitLen := ratio.BitLen(); bitLen > 160 {
		ratio.Rsh(&ratio, 98).Lsh(&ratio, 98)
	} else if bitLen > 128 {
		ratio.Rsh(&ratio, 66).Lsh(&ratio, 66)
	} else if bitLen > 96 {
		ratio.Rsh(&ratio, 34).Lsh(&ratio, 34)
	} else {
		ratio.Rsh(&ratio, 2).Lsh(&ratio, 2)
	}

	return ratio
}

// LevelToPriceX128 ports src/math/levels.sol#levelToPriceX128:
// priceX128 = floor(tickToSqrtRatio(level * 100).toFixed()^2 / 2^128).
func LevelToPriceX128(level int32) (uint256.Int, error) {
	if !IsValidLevel(level) {
		return uint256.Int{}, ErrInvalidLevel
	}
	sqrtRatio := ToSqrtRatio(level * LevelTickSpacing)
	// sqrtRatio < 2^192, so sqrtRatio^2 < 2^384 and hi < 2^128.
	hi, lo := big256.Mul512(&sqrtRatio, &sqrtRatio)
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

// BitmapWordsSpanned counts the extra 256-level bitmap words spanned between startLevel and limitLevel.
func BitmapWordsSpanned(startLevel, limitLevel int32) uint32 {
	startWord := (startLevel + LevelIndexOffset) >> 8
	limitWord := (limitLevel + LevelIndexOffset) >> 8
	if startWord >= limitWord {
		return uint32(startWord - limitWord)
	}
	return uint32(limitWord - startWord)
}

// EstimateTakeGas computes the gas cost of a single LimitOrders take hop, combining Ekubo's route
// base cost, cold LimitOrders contract access, and the LimitOrdersGasTest.json forward execution model.
func EstimateTakeGas(exhaustedLevels, extraBitmapWords uint32) int64 {
	gas := BaseGasCost + ColdLimitOrdersAccessGas + BaseTakeForwardGas
	if exhaustedLevels > 0 {
		gas += FirstExhaustedLevelGas + int64(exhaustedLevels-1)*ExtraExhaustedLevelGas
	}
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
