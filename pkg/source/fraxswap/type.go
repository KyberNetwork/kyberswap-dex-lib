package fraxswap

import "github.com/holiman/uint256"

type Metadata struct {
	Offset int `json:"offset"`
}

type Extra struct {
	Reserve0 *uint256.Int `json:"reserve0"`
	Reserve1 *uint256.Int `json:"reserve1"`
	Fee      *uint256.Int `json:"fee"`
}

// ReserveAfterTwammOutput must declare every ABI output, or the unpack fails.
type ReserveAfterTwammOutput struct {
	Reserve0                  *uint256.Int
	Reserve1                  *uint256.Int
	LastVirtualOrderTimestamp *uint256.Int
	TwammReserve0             *uint256.Int
	TwammReserve1             *uint256.Int
}

type FeeOutput struct {
	Fee *uint256.Int
}

type Gas struct {
	Swap int64
}

type Meta struct {
	SwapFee      uint32 `json:"swapFee"`
	FeePrecision uint32 `json:"feePrecision"`
	BlockNumber  uint64 `json:"blockNumber"`
}
