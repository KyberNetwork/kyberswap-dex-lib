package spirehypercoreprop

import "github.com/holiman/uint256"

type StaticExtra struct {
	PxDen     string `json:"pxDen"`
	SpotIndex uint32 `json:"spotIndex"`
}

type Extra struct {
	Bid            uint64 `json:"bid"`
	Ask            uint64 `json:"ask"`
	BaseHalfSpread uint16 `json:"baseHalfSpread"`
	SkewMax        uint16 `json:"skewMax"`
	ImpactSlope    uint16 `json:"impactSlope"`
	Paused         bool   `json:"paused"`
	SpotPx         uint64 `json:"spotPx"`
	MaxDev         uint16 `json:"maxDev"`
	SkipSpotCheck  bool   `json:"skipSpotCheck"`
}

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
}

type bboRes struct {
	Bid *uint256.Int
	Ask *uint256.Int
}

type reservesRes struct {
	Reserve0 *uint256.Int
	Reserve1 *uint256.Int
}

type paramsRes struct {
	BaseHalfSpread uint16
	SkewMax        uint16
	ImpactSlope    uint16
	MaxDev         uint16
	Paused         bool
	SkipSpotCheck  bool
}
