package bancorv21

import (
	"errors"
	"strings"

	"github.com/holiman/uint256"
)

const (
	PPM_RESOLUTION = 1000000

	StandardPoolConverterType uint16 = 3
	StandardPoolReserveWeight uint32 = 500000

	getAnchorCount             = "getAnchorCount"
	registryGetAnchors         = "getAnchors"
	getConvertersByAnchors     = "getConvertersByAnchors"
	getConvertibleTokenAnchors = "getConvertibleTokenAnchors"
	getConvertibleTokens       = "getConvertibleTokens"
	DexType                    = "bancor-v21"
	DexTypeBancorV21InnerPool  = "bancor-v21-inner-pool"

	reserveZero            = "0"
	converterGetTokenCount = "connectorTokenCount"
	converterGetTokens     = "connectorTokens"
	converterGetReserve    = "getConnectorBalance"
	converterGetFee        = "conversionFee"
	converterGetType       = "converterType"
	converterIsActive      = "isActive"
	converterReserveWeight = "reserveWeight"
	// BancorTokenAddress bnt anchor token as anchor token for path finder
)

var (
	defaultGas         = Gas{Swap: 60000}
	ppmResolution      = uint256.NewInt(PPM_RESOLUTION)
	BancorTokenAddress = strings.ToLower("0x1F573D6Fb3F13d689FF844B4cE37794d79a7FF1C")

	ErrPairAddressNotMatchAnchor = errors.New("pair address not match anchor")
	ErrInvalidToken              = errors.New("invalid token")
	ErrInvalidPath               = errors.New("invalid inner anchor path")
	ErrInvalidAnchor             = errors.New("invalid anchor")
	ErrInvalidReserve            = errors.New("invalid reserve")
	ErrMathOverflow              = errors.New("math overflow")
	ErrInvalidAmount             = errors.New("invalid amount")
)
