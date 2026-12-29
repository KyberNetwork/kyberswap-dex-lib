package camelot

import (
	"github.com/holiman/uint256"

	"github.com/ethereum/go-ethereum/common"
)

type Metadata struct {
	Offset uint64
}

type StaticExtra struct {
	FeeDenominator *uint256.Int `json:"feeDenominator"`
}
type Factory struct {
	FeeTo         common.Address `json:"feeTo"`
	OwnerFeeShare *uint256.Int   `json:"ownerFeeShare"`
}

type Extra struct {
	StableSwap           bool         `json:"stableSwap"`
	Token0FeePercent     *uint256.Int `json:"token0FeePercent"`
	Token1FeePercent     *uint256.Int `json:"token1FeePercent"`
	PrecisionMultiplier0 *uint256.Int `json:"precisionMultiplier0"`
	PrecisionMultiplier1 *uint256.Int `json:"precisionMultiplier1"`

	Factory *Factory `json:"factory"`
}

type Pair struct {
	Reserve0             *uint256.Int
	Reserve1             *uint256.Int
	StableSwap           bool
	Token0FeePercent     uint16
	Token1FeePercent     uint16
	PrecisionMultiplier0 *uint256.Int
	PrecisionMultiplier1 *uint256.Int
}

// SwapInfo carries the fee, which leaves the pair's reserves.
type SwapInfo struct {
	Fee uint256.Int `json:"-"`
}

type Gas struct {
	Swap int64
}

type Meta struct {
	SwapFee      uint32 `json:"swapFee"`
	FeePrecision uint32 `json:"feePrecision"`
	BlockNumber  uint64 `json:"blockNumber"`
}
