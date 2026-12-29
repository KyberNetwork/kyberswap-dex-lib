package pancakestable

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/curve"
)

const (
	DexType = curve.PoolTypePancakeStable

	factoryMethodPairLength       = "pairLength"
	factoryMethodSwapPairContract = "swapPairContract"

	poolMethodNCoins       = "N_COINS"
	poolMethodRates        = "RATES"
	poolMethodPrecisionMul = "PRECISION_MUL"
	poolMethodCoins        = "coins"
	poolMethodToken        = "token"
)
