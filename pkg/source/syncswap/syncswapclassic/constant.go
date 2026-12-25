package syncswapclassic

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/syncswap"
)

var (
	DefaultGas = syncswap.Gas{Swap: 300000}
	MaxFee     = uint256.NewInt(100000)
)
