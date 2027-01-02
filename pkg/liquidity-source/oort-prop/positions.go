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

// singleAmount checks the net transfer on Deposited or Withdrawn.
func (ev event) singleAmount(token0 bool) (uint256.Int, error) {
	amount, other := ev.data[1], ev.data[2]
	if !token0 {
		amount, other = other, amount
	}
	if amount.IsZero() || !other.IsZero() {
		return uint256.Int{}, errInvalidFees
	}
	return amount, nil
}

func (e *Extra) valuedDeposit(fee, deposit, valued event) error {
	if deposit.indexed[0] != valued.indexed[0] {
		return errInvalidFees
	}
	token0 := !valued.indexed[1].IsZero()
	payment, err := deposit.singleAmount(token0)
	if err != nil {
		return err
	}
	s := &e.Snapshot
	other := s.Reserve1
	if !token0 {
		other = s.Reserve0
	}
	price := valued.data[0]
	if price.IsZero() != other.IsZero() {
		return errInvalidFees
	}
	// Direct entries use payment atoms. Otherwise use the receipt's price
	// and pre-deposit reserves. A uint112 amount times a weight fits in 192 bits.
	if !price.IsZero() {
		a, b := s.weightsAt(price.Uint64())
		if !token0 {
			a = b
		}
		payment = mul(payment, a)
	}
	if payment != valued.data[1] {
		return errInvalidFees
	}
	if err := s.allocateValued(fee, valued); err != nil {
		return err
	}
	return e.changePosition(deposit, true)
}

func (e *Extra) changePosition(ev event, virtual bool) error {
	s := &e.Snapshot
	id := ev.indexed[0].Uint64()
	shares, a, b := ev.data[0], ev.data[1], ev.data[2]
	if !ev.indexed[0].IsUint64() || id == 0 || shares.IsZero() || (a.IsZero() && b.IsZero()) {
		return errInvalidFees
	}
	burn := ev.name == "Withdrawn"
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
		// Matched deposits round up on every funded side. A missing
		// conversion must not turn a single-token payment into a normal mint.
		if !virtual && !s.Fees.TotalUnits.IsZero() && (a.IsZero() != s.Reserve0.IsZero() || b.IsZero() != s.Reserve1.IsZero()) {
			return errInvalidFees
		}
		e.PositionCount = id
		e.Positions[id] = &position{ev.indexed[1].Uint64(), shares, s.Fees.FeeGrowth}
	}
	f, err := e.totals()
	if err != nil {
		return err
	}
	if burn && !virtual {
		// The burned units are the supply difference at unchanged growth.
		// ExecutionFacet._payout floors both claims, including dust.
		supply := s.Fees.TotalUnits
		units := sub(supply, f.TotalUnits)
		if a != mulDiv(s.Reserve0, units, supply) || b != mulDiv(s.Reserve1, units, supply) {
			return errInvalidFees
		}
	}
	s.Fees = f
	return s.reserves(a, b, burn, burn)
}
