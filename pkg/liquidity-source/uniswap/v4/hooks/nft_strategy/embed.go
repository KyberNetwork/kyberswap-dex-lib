package nftstrat

import _ "embed"

//go:embed abis/Hook.json
var hookABIJson []byte

//go:embed abis/Strategy.json
var strategyABIJson []byte
