package usdfi

import (
	"github.com/holiman/uint256"

	"github.com/ethereum/go-ethereum/common"
)

type Metadata struct {
	Offset int `json:"offset"`
}

type USDFiMetadata struct {
	Dec0 *uint256.Int
	Dec1 *uint256.Int
	R0   *uint256.Int
	R1   *uint256.Int
	St   bool
	T0   common.Address
	T1   common.Address
}

type StaticExtra struct {
	Stable bool `json:"stable"`
}

type MetaInfo struct {
	Stable      bool   `json:"stable"`
	BlockNumber uint64 `json:"blockNumber"`
}

type Extra struct {
	FactoryPaused bool `json:"factoryPaused"`
}

type Reserves struct {
	Reserve0           *uint256.Int
	Reserve1           *uint256.Int
	BlockTimestampLast *uint256.Int
}

type Gas struct {
	Swap int64
}
