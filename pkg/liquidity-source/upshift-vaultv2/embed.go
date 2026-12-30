package upshiftvaultv2

import _ "embed"

//go:embed abi/Vault.json
var vaultABIJson []byte

//go:embed abi/AssetsWhitelist.json
var assetsWhitelistABIJson []byte

//go:embed abi/Oracle.json
var oracleABIJson []byte

//go:embed abi/ERC20.json
var erc20ABIJson []byte

//go:embed abi/SendersWhitelist.json
var sendersWhitelistABIJson []byte
