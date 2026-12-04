package unipoolv3

import (
	"github.com/ethereum/go-ethereum/common"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// Extra is the pair's tracked state. A pair the tracker refused, whose beacon serves code this source does not port,
// has none and is not quoted.
type Extra struct {
	State *sdk.State `json:"state,omitempty"`
	// BlockHash is the hash of the block State was read at: the next read resumes from it.
	BlockHash common.Hash `json:"blockHash"`
	// Codehash is the code hash of the implementation State was read for.
	Codehash string `json:"codehash,omitempty"`
}

// StaticExtra is what the pair's creation log fixes.
type StaticExtra struct {
	Factory string `json:"factory"`
	// CreationBlock is the first block whose logs can name a tick of the pair.
	CreationBlock uint64 `json:"creationBlock"`
}

// SwapInfo is what CalcAmountOut hands to UpdateBalance and to the encoder.
type SwapInfo struct {
	// KStar is the hint to pass to swapWithHint(params, kStar). It moves where the swap's search starts and so its gas,
	// never its output.
	KStar uint16 `json:"kStar"`

	// post is the pair's state after the swap, in the same transaction, and now the block time the swap ran at.
	post *sdk.State
	now  uint64
}
