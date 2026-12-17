package boltprop

// StaticExtra holds the immutable routing data of one route (pool, quote token -> base token).
type StaticExtra struct {
	Pool string `json:"pool"`
}

// PoolMeta is what the encoder needs: the Bolt pool to call swap() on.
type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
	Pool        string `json:"pool"`
}
