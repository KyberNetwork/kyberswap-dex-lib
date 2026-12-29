package boltprop

// Config lists Bolt's pools from its SwapFees registry.
type Config struct {
	DexID string `json:"dexID"`
	// SwapFees is the registry whose getAllPoolFeeConfigs() lists every pool. Empty lists no pools.
	SwapFees string `json:"swapFees"`
}
