package deli

import _ "embed"

//go:embed abis/DeliHookConstantProduct.json
var constantProductABIJson []byte

//go:embed abis/DeliHook.json
var deliHookABIJson []byte
