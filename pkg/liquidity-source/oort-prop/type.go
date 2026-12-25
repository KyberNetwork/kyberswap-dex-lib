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

// Zero decimals, false pause flags and zero accounting fields are valid.
// Require explicit values so partial JSON cannot silently enable a route.
func (s *Snapshot) UnmarshalJSON(data []byte) error {
	var w struct {
		Reserve0, Reserve1   *uint256.Int
		Decimals0, Decimals1 *uint8
		Parameters           struct {
			LinearCoefficientX60, Lambda1X58, AlphaX60, Lambda2X58 *uint64
		}
		Oracle struct {
			PriceE6   *uint64
			SpreadPPM *uint16
		}
		Fees struct {
			TotalUnits, TotalShares, ProtocolWeight, ProtocolUnits *uint256.Int
			FeeGrowth, HighestFloor                                *int256.Int
			HasFloor                                               *bool
		}
		Pauses struct {
			Paused, ZeroForOne, OneForZero *bool
		}
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	c, o, f, p := w.Parameters, w.Oracle, w.Fees, w.Pauses
	if w.Reserve0 == nil || w.Reserve1 == nil || w.Decimals0 == nil || w.Decimals1 == nil ||
		c.LinearCoefficientX60 == nil || c.Lambda1X58 == nil || c.AlphaX60 == nil || c.Lambda2X58 == nil ||
		o.PriceE6 == nil || o.SpreadPPM == nil ||
		f.TotalUnits == nil || f.TotalShares == nil || f.ProtocolWeight == nil || f.ProtocolUnits == nil ||
		f.FeeGrowth == nil || f.HighestFloor == nil || f.HasFloor == nil ||
		p.Paused == nil || p.ZeroForOne == nil || p.OneForZero == nil {
		return errInvalidSnapshot
	}
	*s = Snapshot{
		Reserve0: *w.Reserve0, Reserve1: *w.Reserve1, Decimals0: *w.Decimals0, Decimals1: *w.Decimals1,
		Parameters: CurveParameters{*c.LinearCoefficientX60, *c.Lambda1X58, *c.AlphaX60, *c.Lambda2X58},
		Oracle:     OracleQuote{*o.PriceE6, *o.SpreadPPM},
		Fees: FeeState{
			TotalUnits: *f.TotalUnits, TotalShares: *f.TotalShares, ProtocolWeight: *f.ProtocolWeight,
			ProtocolUnits: *f.ProtocolUnits, FeeGrowth: *f.FeeGrowth, HighestFloor: *f.HighestFloor, HasFloor: *f.HasFloor,
		},
		Pauses: Pauses{*p.Paused, *p.ZeroForOne, *p.OneForZero},
	}
	return nil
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
