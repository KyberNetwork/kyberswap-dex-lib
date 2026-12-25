package wombatlsd

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/wombat"
)

var (
	DefaultGas  = wombat.Gas{Swap: 88000}
	minCovRatio = uint256.NewInt(1e16) // 1% of WAD
)
