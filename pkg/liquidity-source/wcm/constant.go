package wcm

import (
	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

const (
	DexType = "wcm"

	maxOrderBookLevels = 100

	defaultBaseGas = 200000
)

var (
	DefaultGas = Gas{
		Base: defaultBaseGas,
	}

	Zero = big256.U0
	One  = big256.U1
	Ten  = big256.U10

	FeeDivisor = uint256.NewInt(100000)

	PricePrecisionMultiplier = big256.TenPow(18)

	Mask8   = uint256.NewInt(0xFF)
	Mask16  = uint256.NewInt(0xFFFF)
	Mask32  = uint256.NewInt(0xFFFFFFFF)
	Mask64  = uint256.NewInt(^uint64(0))
	Mask160 = new(uint256.Int).SubUint64(new(uint256.Int).Lsh(One, 160), 1)

	VaultTokenIdShift          = 200
	VaultErc20DecimalsShift    = 184
	VaultPositionDecimalsShift = 168

	DepthQty1Shift   = 192
	DepthPrice1Shift = 128
	DepthQty2Shift   = 64

	ConfigTakerFeeShift   = 64
	ConfigToMaxFeeShift   = 120
	ConfigFromMaxFeeShift = 184
)
