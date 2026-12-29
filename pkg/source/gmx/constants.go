package gmx

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	DexTypeGmx = "gmx"

	FlagArbitrumSeqOffline = "0xa438451d6458044c3c8cd2f6f31c91ac882a6d91"

	defaultGas = 286524
)

var (
	BasisPointsDivisor = big256.UBasisPoint
	PricePrecision     = big256.TenPow(30)
	USDGDecimals       = uint256.NewInt(18)
	OneUSD             = PricePrecision
)

// subBps returns BasisPointsDivisor - bps, floored at 0. The contract keeps bps below the divisor (SafeMath reverts).
func subBps(bps *uint256.Int) *uint256.Int {
	var z uint256.Int
	if bps.Lt(BasisPointsDivisor) {
		z.Sub(BasisPointsDivisor, bps)
	}
	return &z
}
