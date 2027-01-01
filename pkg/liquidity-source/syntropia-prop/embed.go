package syntropiaprop

import _ "embed"

//go:embed abis/Pool.json
var poolABIData []byte

//go:embed abis/Lens.json
var lensABIData []byte

//go:embed abis/Pricing.json
var pricingABIData []byte

//go:embed abis/Vault.json
var vaultABIData []byte
