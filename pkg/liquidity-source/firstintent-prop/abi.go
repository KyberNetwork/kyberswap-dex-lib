package firstintentprop

import "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/abi"

var (
	priceSourceABI    = abi.MustParseABI(priceSourceABIData)
	pairABI           = abi.MustParseABI(pairABIData)
	vaultABI          = abi.MustParseABI(vaultABIData)
	routerRegistryABI = abi.MustParseABI(routerRegistryABIData)
	// arbSysABI reads the chain's own block number on an Arbitrum chain (arbitrumChains).
	arbSysABI = abi.MustParseABI([]byte(`[{"type":"function","name":"arbBlockNumber","stateMutability":"view",` +
		`"inputs":[],"outputs":[{"type":"uint256"}]}]`))
)
