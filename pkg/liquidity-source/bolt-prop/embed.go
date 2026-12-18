package boltprop

import _ "embed"

// Bolt SwapFees.getPools and the LiquidityPool views this package calls.
//
//go:embed abis/BoltPool.json
var abiJSON []byte
