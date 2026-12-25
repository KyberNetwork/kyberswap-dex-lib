package wombatstable

const (
	DexType = "velocore-v2-wombat-stable"

	registryMethodGetPools = "getPools"
	lensMethodQueryPool    = "queryPool"
	poolMethodTokenInfo    = "tokenInfo"
)

const maxAmountBits = 190

var (
	defaultGas = Gas{SwapNoConvert: 161550, SwapConvertIn: 347250, SwapConvertOut: 457350}
)
