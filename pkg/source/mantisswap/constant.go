package mantisswap

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	DexTypeMantisSwap = "mantisswap"

	mainPoolMethodLpList     = "lpList"
	mainPoolMethodLpRatio    = "lpRatio"
	mainPoolMethodBaseFee    = "baseFee"
	mainPoolMethodSwapAlloed = "swapAllowed"
	mainPoolMethodPaused     = "paused"
	mainPoolMethodSlippageA  = "slippageA"
	mainPoolMethodSlippageN  = "slippageN"
	mainPoolMethodSlippageK  = "slippageK"

	lpMethodDecimals       = "decimals"
	lpMethodAsset          = "asset"
	lpMethodLiability      = "liability"
	lpMethodLiabilityLimit = "liabilityLimit"
	lpMethodUnderlier      = "underlier"

	zeroString = "0"
)

var (
	DefaultGas = Gas{Swap: 400000}
	One18      = big256.TenPow(18)
	One        = uint256.MustFromHex("0x10000000000000000")
	Ln2        = uint256.MustFromHex("0xb17217f7d1cf79ac")
)
