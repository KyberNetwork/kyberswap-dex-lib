package firstintentprop

import _ "embed"

//go:embed abi/PriceSource.json
var priceSourceABIData []byte

//go:embed abi/Pair.json
var pairABIData []byte

//go:embed abi/Vault.json
var vaultABIData []byte

//go:embed abi/RouterRegistry.json
var routerRegistryABIData []byte
