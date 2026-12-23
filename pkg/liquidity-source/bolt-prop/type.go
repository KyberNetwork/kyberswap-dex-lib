package boltprop

// StaticExtra holds the Bolt pool of each direction of a token pair: Pools[i] takes Tokens[i] as quote
// token and sells Tokens[1-i], its base token. "" means Bolt has no pool for that direction.
type StaticExtra struct {
	Pools [2]string `json:"pools"`
}

// PoolMeta is what the encoder needs: the Bolt pool to call swap() on.
type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
	Pool        string `json:"pool"`
}
