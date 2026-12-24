package platypus

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	oracleTypeNone       = "None"
	oracleTypeChainlink  = "Chainlink"
	oracleTypeStakedAvax = "StakedAvax"
)

const (
	PoolTypePlatypusBase = "platypus-base"
	PoolTypePlatypusAvax = "platypus-avax"
	PoolTypePlatypusPure = "platypus-pure"
)

const (
	DexTypePlatypus = "platypus"

	addressZero       = "0x0000000000000000000000000000000000000000"
	addressStakedAvax = "0x2b2c81e08f1af8835a78bb2a90ae924ace0ea4be"
)

const (
	poolMethodAssetOf           = "assetOf"
	poolMethodGetC1             = "getC1"
	poolMethodGetHaircutRate    = "getHaircutRate"
	poolMethodGetPriceOracle    = "getPriceOracle"
	poolMethodGetRetentionRatio = "getRetentionRatio"
	poolMethodGetSlippageParamK = "getSlippageParamK"
	poolMethodGetSlippageParamN = "getSlippageParamN"
	poolMethodGetTokenAddresses = "getTokenAddresses"
	poolMethodGetXThreshold     = "getXThreshold"
	poolMethodPaused            = "paused"

	assetMethodCash             = "cash"
	assetMethodDecimals         = "decimals"
	assetMethodLiability        = "liability"
	assetMethodUnderlyingToken  = "underlyingToken"
	assetMethodAggregateAccount = "aggregateAccount"

	stakedAvaxMethodGetPooledAvaxByShares = "getPooledAvaxByShares"
)

var (
	WAD = big256.TenPow(18)
	RAY = big256.TenPow(27)

	halfWAD = new(uint256.Int).Rsh(WAD, 1)
	halfRAY = new(uint256.Int).Rsh(RAY, 1)

	DefaultGas = Gas{Swap: 88000}
)
