package kokonutcrypto

import (
	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	DexTypeKokonutCrypto = "kokonut-crypto"

	registryMethodPoolCount = "poolCount"
	registryMethodPoolList  = "poolList"

	poolMethodCoins                          = "coins"
	poolMethodDecimals                       = "decimals"
	poolMethodToken                          = "token"
	poolMethodA                              = "A"
	poolMethodBalances                       = "balances"
	poolMethodD                              = "D"
	poolMethodGamma                          = "gamma"
	poolMethodFeeGamma                       = "feeGamma"
	poolMethodMidFee                         = "midFee"
	poolMethodOutFee                         = "outFee"
	poolMethodFutureAGammaTime               = "futureAGammaTime"
	poolMethodFutureA                        = "futureA"
	poolMethodFutureGamma                    = "futureGamma"
	poolMethodInitialAGammaTime              = "initialAGammaTime"
	poolMethodInitialA                       = "initialA"
	poolMethodInitialGamma                   = "initialGamma"
	poolMethodLastPricesTimestamp            = "lastPricesTimestamp"
	poolMethodXcpProfit                      = "xcpProfit"
	poolMethodVirtualPrice                   = "virtualPrice"
	poolMethodAllowedExtraProfit             = "allowedExtraProfit"
	poolMethodAdjustmentStep                 = "adjustmentStep"
	poolMethodMaHalfTime                     = "maHalfTime"
	poolMethodPriceScale                     = "priceScale"
	poolMethodPriceOracle                    = "priceOracle"
	poolMethodLastPrices                     = "lastPrices"
	poolMethodMinRemainingPostRebalanceRatio = "minRemainingPostRebalanceRatio"

	erc20MethodTotalSupply = "totalSupply"

	zeroString = "0"
)

var (
	DefaultGas          = Gas{Exchange: 220000}
	MinGamma            = big256.TenPow(10)
	MaxGamma            = new(uint256.Int).Mul(big256.U2, big256.TenPow(16))
	AMultiplier         = big256.TenPow(4)
	MinA                = uint256.NewInt(4 * 10000 / 10) // 4 == NCoins ** NCoins, NCoins = 2
	MaxA                = uint256.NewInt(4 * 10000 * 100000)
	PrecisionPriceScale = big256.TenPow(18)
	PrecisionFee        = big256.TenPow(10)
)
