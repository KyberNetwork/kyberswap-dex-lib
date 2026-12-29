package liquiditybookv20

import (
	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	DexTypeLiquidityBookV20 = "liquiditybook-v20"
)

const (
	factoryMethodGetNumberOfLBPairs = "getNumberOfLBPairs"
	factoryMethodAllLBPairs         = "allLBPairs"

	pairMethodTokenX           = "tokenX"
	pairMethodTokenY           = "tokenY"
	pairMethodFeeParameters    = "feeParameters"
	pairMethodGetReservesAndID = "getReservesAndId"
	pairMethodGetBin           = "getBin"
)

const (
	binChunk = 100

	graphFirstLimit = 1000

	basisPointMax = 10000

	scaleOffset = 128

	realIDShift = 1 << 23

	baseGas   = 71109
	perBinGas = 14992
)

var (
	scale          = new(uint256.Int).Lsh(big256.U1, scaleOffset)
	precison       = big256.BONE
	uBasisPointMax = uint256.NewInt(basisPointMax)
	powU           = uint256.NewInt(0x100000)
)
