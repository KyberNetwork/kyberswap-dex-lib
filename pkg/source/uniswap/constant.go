package uniswap

import (
	"errors"
	"math/big"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	DexTypeUniswap = "uniswap"
)

var (
	defaultGas   = Gas{SwapBase: 60000}
	bOne         = big256.TenPow(18)
	bOneFloat, _ = new(big.Float).SetString("1000000000000000000")

	ErrInvalidSwapFee   = errors.New("swap fee above 100%")
	ErrAmountInOverflow = errors.New("amountIn overflows")
)
