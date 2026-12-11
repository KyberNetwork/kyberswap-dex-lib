package unipoolv3

import (
	"github.com/ethereum/go-ethereum/common"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// Extra is the pair's tracked state. A pair the tracker refused, whose own code is not the beacon proxy or whose beacon
// serves code this source does not port, has none and is not quoted.
type Extra struct {
	State *sdk.State `json:"state,omitempty"`
	// BlockHash is the hash of the block State was read at: the next read resumes from it.
	BlockHash common.Hash `json:"blockHash,omitzero"`
	// Codehash is the code hash of the implementation State was read for.
	Codehash string `json:"codehash,omitempty"`
	// TokenGasSkew is the gas skew of the pair's two tokens (Config.TokenGasSkew), absent when the config does not list
	// both.
	TokenGasSkew *[2][2]int64 `json:"tokenGasSkew,omitempty"`
}

type StaticExtra struct {
	// CreationBlock is the first block whose logs can name a tick of the pair.
	CreationBlock uint64 `json:"creationBlock"`
}

// SwapInfo is what CalcAmountOut hands to UpdateBalance and to the encoder.
type SwapInfo struct {
	// KStar is the hint to pass to swapWithHint(params, kStar). It moves where the swap's search starts and so its gas,
	// never its output.
	KStar uint16 `json:"kStar"`
	// IsToken0Out is swapWithHint's direction. The pair keeps its tokens in creation order, not sorted by address, so
	// the encoder cannot derive it.
	IsToken0Out bool `json:"isToken0Out"`

	// post is the pair's state after the swap, in the same transaction, and now the block time the swap ran at.
	post *sdk.State
	now  uint64
	// out is the OUT token's index and walls the walls the swap wrote, for the gas of the transaction's next swaps.
	out   uint8
	walls []sdk.Wall
}
