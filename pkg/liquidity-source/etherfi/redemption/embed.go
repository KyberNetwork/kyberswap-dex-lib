package redemption

import _ "embed"

//go:embed abis/RedemptionManager.json
var managerABIData []byte

//go:embed abis/Dependencies.json
var depsABIData []byte
