package kalos

import abiutil "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"

var (
	kalosDynamicABI = abiutil.MustParseABI(kalosDynamicABIJson)
	poolManagerABI  = abiutil.MustParseABI(poolManagerABIJson)
)
