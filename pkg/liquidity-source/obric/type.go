package obric

import (
	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
)

type PoolState struct {
	DecimalsX       uint8
	DecimalsY       uint8
	MultYBase       *uint256.Int
	ReserveX        *uint256.Int
	ReserveY        *uint256.Int
	CurrentXK       *uint256.Int
	PreK            *uint256.Int
	FeeMillionth    uint64
	PriceMaxAge     *uint256.Int
	PriceUpdateTime *uint256.Int
	IsLocked        bool
	Diff            *int256.Int
	Enable          bool
}

type StaticExtra struct {
	PoolId    int    `json:"pId"`
	MultYBase string `json:"mYB"`

	DependenciesStored bool `json:"ds,omitempty"`
}

type Extra struct {
	ReserveX        string `json:"rX"`
	ReserveY        string `json:"rY"`
	CurrentXK       string `json:"currentXK"`
	PreK            string `json:"preK"`
	FeeMillionth    uint64 `json:"feeMillionth"`
	PriceMaxAge     uint64 `json:"pMaxAge"`
	PriceUpdateTime uint64 `json:"priceUpdateTime"`
	IsLocked        bool   `json:"IsLocked,omitempty"`
	Enable          bool   `json:"enable,omitempty"`
}

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
	IsXtoY      bool   `json:"isXtoY,omitempty"`
}

type poolsPreKEvent struct {
	PreKs []uint256.Int
}
