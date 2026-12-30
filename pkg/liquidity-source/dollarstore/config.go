package dollarstore

// Config is filled from the consumer's per-dex properties; DollarStore is the proxy.
type Config struct {
	DexID       string `json:"dexId"`
	DollarStore string `json:"dollarStore"`
}
