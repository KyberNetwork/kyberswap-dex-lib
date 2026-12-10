package dexT1

import _ "embed"

//go:embed abis/dexReservesResolver.json
var dexReservesResolverJSON []byte

//go:embed abis/ERC20.json
var erc20JSON []byte

//go:embed abis/storageRead.json
var storageReadJSON []byte

//go:embed abis/dexT1Pool.json
var dexT1PoolJSON []byte

//go:embed abis/liquidityModule.json
var liquidityModuleJSON []byte
