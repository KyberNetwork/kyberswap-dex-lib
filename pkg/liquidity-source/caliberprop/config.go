package caliberprop

type Config struct {
	DexID string `json:"dexID"`
	// Address and Addresses are merged (Address first); at least one contract is required.
	Address   string   `json:"address"`
	Addresses []string `json:"addresses"`
}
