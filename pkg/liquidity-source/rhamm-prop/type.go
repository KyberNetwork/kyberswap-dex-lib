package rhammprop

// StaticExtra holds the immutable routing data of one asset market.
type StaticExtra struct {
	Vault   string `json:"vault"`
	AssetID uint8  `json:"assetId"`
}

// PoolMeta is what the encoder needs: the vault to approve and call, and the asset id.
type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
	Vault       string `json:"vault"`
	AssetID     uint8  `json:"assetId"`
	// QuoteToken is USDG. The vault's buy direction is USDG in.
	QuoteToken      string `json:"quoteToken"`
	ApprovalAddress string `json:"approvalAddress"`
}
