package cpmm

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	DexType = "velocore-v2-cpmm"

	factoryMethodPoolsLength = "poolsLength"
	factoryMethodPoolList    = "poolList"

	poolMethodPoolBalances   = "poolBalances"
	poolMethodRelevantTokens = "relevantTokens"
	poolMethodTokenWeights   = "tokenWeights"
	poolMethodFee1e9         = "fee1e9"
	poolMethodFeeMultiplier  = "feeMultiplier"

	reserveZero = "0"
)

const (
	// `maxPoolTokenNumber` is equal to `_MAX_TOKENS` (fixed in smart contract, which is 4) add 1 lp token.
	// https://github.com/velocore/velocore-contracts/blob/master/src/pools/constant-product/ConstantProductPool.sol#L47
	maxPoolTokenNumber = 5

	lpTokenNumber = 1

	unknownInt = -1
)

const maxAmountBits = 190

var (
	// (1 << 127) - 1
	unknownR = new(uint256.Int).SubUint64(big256.U2Pow127, 1)

	u1e9 = uint256.NewInt(1e9)

	// bounds of a token's growth: 0.01e18 and 100e18
	minGrowth = big256.TenPow(16)
	maxGrowth = big256.TenPow(20)
)

var (
	defaultGas = Gas{Swap: 145000}
)
