package liquistatefun

import _ "embed"

//go:embed abis/BondingCurve.json
var curveABIBytes []byte

//go:embed abis/CoinFactory.json
var factoryABIBytes []byte

//go:embed abis/PriceOracle.json
var oracleABIBytes []byte
