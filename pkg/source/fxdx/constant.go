package fxdx

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	DexTypeFxdx = "fxdx"

	flagArbitrumSeqOffline = "0xa438451d6458044c3c8cd2f6f31c91ac882a6d91"
)

var (
	DefaultGas         = Gas{Swap: 286524}
	BasisPointsDivisor = big256.UBasisPoint
	PricePrecision     = big256.TenPow(30)
	OneUSD             = PricePrecision
	USDFDecimals       = uint256.NewInt(18)
)

// subBps returns BasisPointsDivisor - bps, floored at 0. The contract keeps bps below the divisor (SafeMath reverts).
func subBps(bps *uint256.Int) *uint256.Int {
	var z uint256.Int
	if bps.Lt(BasisPointsDivisor) {
		z.Sub(BasisPointsDivisor, bps)
	}
	return &z
}
