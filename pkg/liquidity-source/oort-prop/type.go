package oortprop

import (
	"encoding/json"
	"errors"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
)

var (
	errInvalidCurve       = errors.New("oort: invalid curve")
	errInvalidSnapshot    = errors.New("oort: invalid snapshot")
	errInvalidFees        = errors.New("oort: invalid fee accounting")
	errQuoteUnavailable   = errors.New("oort: quote unavailable")
	errInsufficientRebate = errors.New("oort: insufficient rebate collateral")
)

type CurveParameters struct {
	LinearCoefficientX60 uint64 `json:"linearCoefficientX60"`
	Lambda1X58           uint64 `json:"lambda1X58"`
	AlphaX60             uint64 `json:"alphaX60"`
	Lambda2X58           uint64 `json:"lambda2X58"`
}

type OracleQuote struct {
	PriceE6   uint64 `json:"priceE6"`
	SpreadPPM uint16 `json:"spreadPpm"`
}

type Pauses struct {
	Paused     bool `json:"paused"`
	ZeroForOne bool `json:"zeroForOne"`
	OneForZero bool `json:"oneForZero"`
}

type FeeState struct {
	TotalUnits     uint256.Int `json:"totalUnits"`
	TotalShares    uint256.Int `json:"totalShares"`
	ProtocolWeight uint256.Int `json:"protocolWeight"`
	ProtocolUnits  uint256.Int `json:"protocolUnits"`
	FeeGrowth      int256.Int  `json:"feeGrowth"`
	HighestFloor   int256.Int  `json:"highestFloor"`
	HasFloor       bool        `json:"hasFloor"`
}

// Snapshot contains only the values needed to price and settle a swap locally.
type Snapshot struct {
	Reserve0   uint256.Int     `json:"reserve0"`
	Reserve1   uint256.Int     `json:"reserve1"`
	Decimals0  uint8           `json:"decimals0"`
	Decimals1  uint8           `json:"decimals1"`
	Parameters CurveParameters `json:"parameters"`
	Oracle     OracleQuote     `json:"oracle"`
	Fees       FeeState        `json:"fees"`
	Pauses     Pauses          `json:"pauses"`
}

// The 256-bit types marshal decimal strings only on addressable fields.
func (s Snapshot) MarshalJSON() ([]byte, error) {
	type wire Snapshot
	return json.Marshal((*wire)(&s))
}

func (f FeeState) MarshalJSON() ([]byte, error) {
	type wire FeeState
	return json.Marshal((*wire)(&f))
}

// Allocation combines FeesAllocated with the signed value from Swap or VirtualSwap.
type Allocation struct {
	FeeValue           int256.Int
	GrowthDelta        int256.Int
	LPUnitsDelta       uint256.Int
	ProtocolUnitsDelta uint256.Int
}

type quoteResult struct {
	AmountIn  uint256.Int
	AmountOut uint256.Int
	FeeValue  int256.Int
	Next      Snapshot
}
