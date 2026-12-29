package sd59x18

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Signed values are two's complement: compare them with Slt/Sgt/Sign and divide with SDiv.
var (
	uUNIT = uint256.NewInt(1e18)

	uMIN_SD59x18 = new(uint256.Int).Lsh(big256.U1, 255)

	uMAX_SD59x18 = new(uint256.Int).SubUint64(uMIN_SD59x18, 1)

	uUNIT_SQUARED = big256.TenPow(36)

	uHALF_UNIT = uint256.NewInt(5e17)

	uEXP2_MAX_INPUT = uint256.MustFromDecimal("191999999999999999999")

	// Exp2 of anything below this is zero.
	uEXP2_MIN_INPUT = new(uint256.Int).Neg(uint256.MustFromDecimal("59794705707972522261"))

	uMIN_CONVERT = new(uint256.Int).SDiv(uMIN_SD59x18, uUNIT)
	uMAX_CONVERT = new(uint256.Int).SDiv(uMAX_SD59x18, uUNIT)

	Zero = SD(big256.U0)
)
