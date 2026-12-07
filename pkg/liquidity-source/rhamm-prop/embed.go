package rhammprop

import _ "embed"

// Vault ABI trimmed to the calls this package makes.

//go:embed abis/RhammVault.json
var abiJSON []byte
