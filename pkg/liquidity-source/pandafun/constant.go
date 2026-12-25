package pandafun

import "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

const defaultGas = 130000
const DexType = "panda-fun"

var (
	oneGwei    = big256.TenPow(9)
	priceScale = big256.TenPow(36)
)
