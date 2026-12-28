package nabla

import (
	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type NablaPoolMeta struct {
	CurveBeta                 *int256.Int `json:"curveBeta"`
	CurveC                    *int256.Int `json:"curveC"`
	BackstopFee               *int256.Int `json:"backstopFee"`
	ProtocolFee               *int256.Int `json:"protocolFee"`
	LpFee                     *int256.Int `json:"lpFee"`
	MaxCoverageRatioForSwapIn *int256.Int `json:"maxCoverageRatioForSwapIn,omitempty"`

	// Surge fees (ppm) from the pool's optional DynamicFeeProvider; zero when unset or expired.
	FeeProvider common.Address `json:"feeProvider"`
	SwapInFee   uint64         `json:"swapInFee,omitempty"`
	SwapOutFee  uint64         `json:"swapOutFee,omitempty"`
}

type NablaPoolState struct {
	Reserve             *int256.Int `json:"reserve"`
	ReserveWithSlippage *int256.Int `json:"reserveWithSlippage"`
	TotalLiabilities    *int256.Int `json:"totalLiabilities"`
	Price               *int256.Int `json:"price"`
}

type NablaPool struct {
	Address common.Address `json:"address"`
	Curve   common.Address `json:"curve"`
	Meta    NablaPoolMeta  `json:"meta"`
	State   NablaPoolState `json:"state"`
}

type SwapFees struct {
	LpFee       *uint256.Int
	BackstopFee *uint256.Int
	ProtocolFee *uint256.Int
}

type SurgeFees struct {
	SwapInFee  *uint256.Int
	SwapOutFee *uint256.Int
}

type Params struct {
	Beta *int256.Int
	C    *int256.Int
}

type Extra struct {
	Pools              []NablaPool    `json:"pools"`
	Oracle             common.Address `json:"oracle"`
	PriceTimestamp     int64          `json:"priceTs,omitempty"` // unix seconds of the last price read
	DependenciesStored bool           `json:"ds,omitempty"`
}

type Meta struct {
	BlockNumber uint64 `json:"blockNumber"`
}

type SwapInfo struct {
	frPoolNewState NablaPoolState
	toPoolNewState NablaPoolState
}

// events. Pointers: nil on a log with no data, as abigen's were.

type reserveUpdatedEvent struct {
	NewReserve, NewReserveWithSlippage, NewTotalLiabilities *uint256.Int
}

type swapFeesSetEvent struct {
	Sender                          common.Address
	LpFee, BackstopFee, ProtocolFee *uint256.Int
}
