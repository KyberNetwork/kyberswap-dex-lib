package syntropiaprop

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"
)

var (
	poolABI    = abi.MustParseABI(poolABIData)
	lensABI    = abi.MustParseABI(lensABIData)
	pricingABI = abi.MustParseABI(pricingABIData)
	vaultABI   = abi.MustParseABI(vaultABIData)
)
