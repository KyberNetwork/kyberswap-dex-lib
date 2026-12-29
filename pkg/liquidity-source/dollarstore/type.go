package dollarstore

import "github.com/holiman/uint256"

// Extra is indexed like entity.Pool.Tokens. Amounts are in the contract's 6-decimal units.
type Extra struct {
	Scales []uint64 `json:"scales"` // token amount of one unit
	Spokes []uint16 `json:"spokes"` // 0 is the hub
	// Limits[i][j] is what swapExactInput can fill from i to j (getSwapQuote): every gate applied.
	Limits [][]uint256.Int `json:"limits"`
	// Queues[i][j] is the queued depth waiting to swap i to j (getQueueDepth). Gas only.
	Queues [][]uint256.Int `json:"queues"`
}
