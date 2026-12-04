package unipoolv3

import (
	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// Extra is the pool's tracked state: the pair's storage a swap reads or writes, both token balances of the pair and
// the block it was read at, as one state document (stateDoc), and the code hash of the implementation the tracker
// checked behind the pair's beacon at that block. A pool the tracker refused (its beacon serves another
// implementation, or the address is not a pair proxy of the beacon) has no state and is not quoted.
type Extra struct {
	State *stateDoc `json:"state,omitempty"`
	// Codehash is extcodehash of the beacon's implementation at the block read; the simulator quotes only the code
	// it ports.
	Codehash string `json:"codehash,omitempty"`
	// LogScan is how far the tracker has read the pair's logs: its next read queries only the blocks after it.
	LogScan *logScanDoc `json:"logScan,omitempty"`
}

// logScanDoc is the block the tracker read the pair's tick-naming logs up to, that block's hash, and every tick
// those logs name since the pair's creation block, ascending.
type logScanDoc struct {
	Block uint64  `json:"block"`
	Hash  string  `json:"hash"`
	Ticks []int32 `json:"ticks"`
}

// StaticExtra is what the pair's creation log fixes.
type StaticExtra struct {
	Factory string `json:"factory"`
	// CreationBlock is the block of the pair's PairCreated log: the tracker reads the ticks the pair's logs name
	// since then.
	CreationBlock uint64 `json:"creationBlock"`
}

// SwapInfo is what CalcAmountOut hands to UpdateBalance and to the encoder.
type SwapInfo struct {
	// KStar is the hint to pass to swapWithHint(params, kStar): 0 for the unhinted search, or the swap's own count
	// of in-path walls when the hinted call costs less gas. Both deliver the same output and leave the same state.
	KStar uint16 `json:"kStar"`

	// post is the pair's state after the swap, in the same transaction (its transient storage included), and now
	// the block time the swap ran at.
	post *sdk.State
	now  uint64
}
