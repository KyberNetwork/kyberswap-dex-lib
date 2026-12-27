package oortprop

type Config struct {
	DexID string   `json:"dexID"`
	Pools []string `json:"pools"`
	// Executors are the msg.sender addresses KyberSwap swaps from.
	Executors []string `json:"executors"`
	// MinPriorityFeeCapWei lets the pool quote without an exemption once the
	// published priority fee cap reaches it. Zero means 0.03 gwei.
	MinPriorityFeeCapWei uint64 `json:"minPriorityFeeCapWei"`
}
