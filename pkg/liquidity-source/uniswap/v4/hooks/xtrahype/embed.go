package xtrahype

import _ "embed"

//go:embed abis/XtraHook.json
var xtraHookABIJson []byte

//go:embed abis/PriceOracle.json
var priceOracleABIJson []byte
