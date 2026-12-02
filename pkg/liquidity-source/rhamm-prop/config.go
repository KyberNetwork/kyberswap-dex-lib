package rhammprop

// Config points at one vault that prices each asset against USDG.
type Config struct {
	DexID string `json:"dexID"`
	// Vault is the proxy address. One proxy holds every asset.
	Vault string `json:"vault"`
}
