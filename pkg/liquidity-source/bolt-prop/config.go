package boltprop

// Config lists Bolt's pools from its SwapFees registry.
type Config struct {
	DexID string `json:"dexID"`
	// SwapFees is the registry whose getPools() lists every pool. Empty until Bolt's mainnet
	// deployment: the lister then returns no pools.
	SwapFees string `json:"swapFees"`
}
