package integral

import (
	"github.com/holiman/uint256"
)

type Gas struct {
	Swap int64
}

type Extra struct {
	IsEnabled      bool   `json:"isEnabled"`
	RelayerAddress string `json:"relayerAddress"`

	Price         *uint256.Int `json:"price,omitempty"`
	InvertedPrice *uint256.Int `json:"invertedPrice,omitempty"`
	SwapFee       *uint256.Int `json:"swapFee,omitempty"`

	Token0LimitMin *uint256.Int `json:"t0LiMi,omitempty"`
	Token1LimitMin *uint256.Int `json:"t1LiMi,omitempty"`

	Token0LimitMaxMultiplier *uint256.Int `json:"t0LiMaMu,omitempty"`
	Token1LimitMaxMultiplier *uint256.Int `json:"t1LiMaMu,omitempty"`
}

type SwapInfo struct {
	RelayerAddress string `json:"relayerAddress"`
}

type MetaInfo struct {
	ApprovalAddress string `json:"approvalAddress,omitempty"`
	BlockNumber     uint64 `json:"blockNumber"`
}

type PoolState struct {
	Price     *uint256.Int
	Fee       *uint256.Int
	LimitMin0 *uint256.Int
	LimitMax0 *uint256.Int
	LimitMin1 *uint256.Int
	LimitMax1 *uint256.Int
}

type PriceByPair struct {
	XDecimals uint8
	YDecimals uint8
	Price     *uint256.Int
}
