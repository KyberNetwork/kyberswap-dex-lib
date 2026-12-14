package unipool

import _ "embed"

//go:embed abis/UniPoolFactory.json
var factoryABIJson []byte

//go:embed abis/UniPoolPair.json
var pairABIJson []byte

//go:embed abis/UniPoolVault.json
var vaultABIJson []byte

// aavePoolABIJson holds the Aave Pool getters the vault relies on, and aToken.scaledBalanceOf.
//
//go:embed abis/AavePool.json
var aavePoolABIJson []byte
