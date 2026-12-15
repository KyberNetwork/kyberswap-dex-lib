package refprice

import _ "embed"

//go:embed abis/Hook.json
var hookABIJson []byte

//go:embed abis/External.json
var externalABIJson []byte
