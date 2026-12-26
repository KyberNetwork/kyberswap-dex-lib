package oortprop

type Config struct {
	DexID string   `json:"dexID"`
	Pools []string `json:"pools"`
	// Executors are the msg.sender addresses KyberSwap swaps from. The pair
	// must exempt every one from its priority fee cap before it is quoted.
	Executors []string `json:"executors"`
}
