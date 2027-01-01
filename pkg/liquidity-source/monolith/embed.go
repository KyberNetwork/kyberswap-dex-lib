package monolith

import _ "embed"

//go:embed abi/Lender.json
var lenderBytes []byte

//go:embed abi/SUsds.json
var sUsdsBytes []byte

//go:embed abi/SparkVault.json
var sparkVaultBytes []byte

//go:embed abi/LitePsm.json
var litePsmBytes []byte
