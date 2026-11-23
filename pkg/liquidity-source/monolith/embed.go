package monolith

import _ "embed"

//go:embed abi/Lender.json
var lenderBytes []byte

//go:embed abi/SUsds.json
var sUsdsBytes []byte
