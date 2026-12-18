package quartzbackstop

import _ "embed"

//go:embed abi/Registry.json
var registryABIData []byte

//go:embed abi/Vault.json
var vaultABIData []byte

//go:embed abi/Share.json
var shareABIData []byte
