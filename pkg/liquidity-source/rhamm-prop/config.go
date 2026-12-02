package rhammprop

// Config lists one vault that prices each asset against USDG.
type Config struct {
	DexID string `json:"dexID"`
	// Vault is the proxy address. One proxy holds every asset.
	Vault string `json:"vault"`
	// AssetIDs are the vault's assetId values to list (NVDA is 16).
	AssetIDs []uint8 `json:"assetIds"`
}
