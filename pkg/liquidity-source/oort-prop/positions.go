package oortprop

import (
	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
)

type position struct {
	Config uint64      `json:"config"`
	Shares uint256.Int `json:"shares"`
	Entry  int256.Int  `json:"entry"`
}

// Derive all LP aggregates from live positions. This also restores the
// maximum rebate floor after the last holder of a given floor leaves.
func (e *Extra) totals() (FeeState, error) {
	current := &e.Snapshot.Fees
	f := FeeState{FeeGrowth: current.FeeGrowth, ProtocolUnits: current.ProtocolUnits, TotalUnits: current.ProtocolUnits}
	for id, p := range e.Positions {
		if p == nil || id == 0 || id > e.PositionCount || p.Config == 0 || p.Config > uint64(len(e.Rates)) || p.Shares.IsZero() {
			return FeeState{}, errInvalidFees
		}
		rate := e.Rates[p.Config-1]
		floor, has, err := rebateFloor(p.Entry, rate)
		if err != nil {
			return FeeState{}, err
		}
		if has && (!f.HasFloor || floor.Gt(&f.HighestFloor)) {
			f.HighestFloor, f.HasFloor = floor, true
		}
		units, err := positionUnits(p.Shares, rate, f.FeeGrowth, p.Entry)
		if err != nil || units.IsZero() {
			return FeeState{}, errInvalidFees
		}
		var weight uint256.Int
		if _, overflow := weight.MulOverflow(&p.Shares, uint256.NewInt(uint64(10000-rate))); overflow {
			return FeeState{}, errInvalidFees
		}
		if _, overflow := f.TotalShares.AddOverflow(&f.TotalShares, &p.Shares); overflow {
			return FeeState{}, errInvalidFees
		}
		if _, overflow := f.ProtocolWeight.AddOverflow(&f.ProtocolWeight, &weight); overflow {
			return FeeState{}, errInvalidFees
		}
		if _, overflow := f.TotalUnits.AddOverflow(&f.TotalUnits, &units); overflow {
			return FeeState{}, errInvalidFees
		}
	}
	return f, nil
}

func (e *Extra) changePosition(ev event, burn bool) error {
	id := ev.indexed[0].Uint64()
	shares := ev.data[0]
	if !ev.indexed[0].IsUint64() || id == 0 || shares.IsZero() {
		return errInvalidFees
	}
	if burn {
		p := e.Positions[id]
		if p == nil || shares.Gt(&p.Shares) {
			return errInvalidFees
		}
		p.Shares.Sub(&p.Shares, &shares)
		if p.Shares.IsZero() {
			delete(e.Positions, id)
		}
	} else {
		if id != e.PositionCount+1 || !ev.indexed[1].IsUint64() {
			return errInvalidFees
		}
		e.PositionCount = id
		e.Positions[id] = &position{ev.indexed[1].Uint64(), shares, e.Snapshot.Fees.FeeGrowth}
	}
	f, err := e.totals()
	if err != nil {
		return err
	}
	e.Snapshot.Fees = f
	return e.Snapshot.reserves(ev.data[1], ev.data[2], burn, burn)
}
