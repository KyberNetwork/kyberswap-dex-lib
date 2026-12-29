package madmex

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const DexTypeMadmex = "madmex"

const flagArbitrumSeqOffline = "0xa438451d6458044c3c8cd2f6f31c91ac882a6d91"

var secondaryPriceFeedVersionByChainID = map[ChainID]SecondaryPriceFeedVersion{
	POLYGON: SecondaryPriceFeedVersion1,
}

var (
	DefaultGas             = Gas{Swap: 286524}
	BasisPointsDivisor     = big256.UBasisPoint
	PricePrecision         = big256.TenPow(30)
	USDGDecimals           = uint256.NewInt(18)
	OneUSD                 = PricePrecision
	FlagArbitrumSeqOffline = "0xa438451d6458044c3c8cd2f6f31c91ac882a6d91"
)

// subBps returns BasisPointsDivisor - bps, floored at 0. The contract keeps bps below the divisor (SafeMath reverts).
func subBps(bps *uint256.Int) *uint256.Int {
	var z uint256.Int
	if bps.Lt(BasisPointsDivisor) {
		z.Sub(BasisPointsDivisor, bps)
	}
	return &z
}
