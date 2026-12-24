package uniswap

type Gas struct {
	SwapBase int64
}

type Meta struct {
	SwapFee     string `json:"swapFee"`
	BlockNumber uint64 `json:"blockNumber"`
}
