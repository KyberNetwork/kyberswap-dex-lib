package oortprop

import (
	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// LiquidityMath.UNITS_PER_SHARE = 10,000 << 112.
var unitsPerShare = uint256.Int{0, 10_000 << 48}

func (f *FeeState) validate() error {
	var step uint256.Int
	_, overflow := step.MulOverflow(&f.TotalShares, big256.UBasisPoint)
	if overflow || f.ProtocolUnits.Gt(&f.TotalUnits) ||
		(f.TotalShares.IsZero() && f.ProtocolUnits != f.TotalUnits) ||
		(f.HasFloor && f.HighestFloor.Gt(&f.FeeGrowth)) ||
		f.ProtocolWeight.Gt(&step) || f.ProtocolWeight.Lt(&step) != f.HasFloor {
		return errInvalidFees
	}
	return nil
}

// rebateFloor keeps a positive claim per share. Zero-rate LPs never pay rebates.
func rebateFloor(entry int256.Int, rate uint16) (int256.Int, bool, error) {
	if rate > 10_000 {
		return int256.Int{}, false, errInvalidFees
	}
	if rate == 0 {
		return int256.Int{}, false, nil
	}
	var distance uint256.Int
	distance.SubUint64(&unitsPerShare, 1)
	distance.Div(&distance, uint256.NewInt(uint64(rate)))
	var floor int256.Int
	if _, overflow := floor.SubOverflow(&entry, (*int256.Int)(&distance)); overflow {
		return int256.Int{}, false, errInvalidFees
	}
	return floor, true, nil
}

func adjustUnits(value, delta uint256.Int, subtract bool) (uint256.Int, error) {
	var overflow bool
	if subtract {
		_, overflow = value.SubOverflow(&value, &delta)
	} else {
		_, overflow = value.AddOverflow(&value, &delta)
	}
	if overflow {
		return uint256.Int{}, errInvalidFees
	}
	return value, nil
}

func positionUnits(shares uint256.Int, rate uint16, growth, entry int256.Int) (uint256.Int, error) {
	var change int256.Int
	if _, overflow := change.SubOverflow(&growth, &entry); overflow || rate > 10_000 {
		return uint256.Int{}, errInvalidFees
	}
	var delta uint256.Int
	delta.Abs((*uint256.Int)(&change))
	if _, overflow := delta.MulOverflow(&delta, uint256.NewInt(uint64(rate))); overflow {
		return uint256.Int{}, errInvalidFees
	}
	perShare, err := adjustUnits(unitsPerShare, delta, change.IsNegative())
	if err != nil {
		return uint256.Int{}, err
	}
	var units uint256.Int
	if _, overflow := units.MulOverflow(&shares, &perShare); overflow {
		return uint256.Int{}, errInvalidFees
	}
	return units, nil
}

// allocate uses the pre-swap supply and wealth. Round down to whole growth
// ticks before splitting the fee between LPs and protocol (LiquidityMath).
func (f FeeState) allocate(fee int256.Int, wealth uint256.Int) (FeeState, error) {
	var units uint256.Int
	units.Abs((*uint256.Int)(&fee))
	if _, overflow := units.MulDivOverflow(&units, &f.TotalUnits, &wealth); overflow || wealth.IsZero() {
		return FeeState{}, errInvalidFees
	}
	a := Allocation{FeeValue: fee, ProtocolUnitsDelta: units}
	if !f.TotalShares.IsZero() {
		// validate bounds the step and protocol weight. The step is at least
		// 10,000, so ticks fit in int256 and both products are <= units.
		var step, ticks uint256.Int
		step.Mul(&f.TotalShares, big256.UBasisPoint)
		ticks.Div(&units, &step)
		a.GrowthDelta = int256.Int(ticks)
		if fee.IsNegative() {
			a.GrowthDelta.Neg(&a.GrowthDelta)
		}
		a.ProtocolUnitsDelta.Mul(&ticks, &f.ProtocolWeight)
		a.LPUnitsDelta.Mul(&ticks, &step)
		a.LPUnitsDelta.Sub(&a.LPUnitsDelta, &a.ProtocolUnitsDelta)
	}
	return f.applyAllocation(a)
}

// applyAllocation also handles confirmed event deltas. The fee determines
// the sign even for protocol-only swaps, where growth is always zero.
func (f FeeState) applyAllocation(a Allocation) (FeeState, error) {
	rebate := a.FeeValue.IsNegative()
	if !a.GrowthDelta.IsZero() && a.GrowthDelta.IsNegative() != rebate {
		return FeeState{}, errInvalidFees
	}
	var total uint256.Int
	if _, overflow := total.AddOverflow(&a.ProtocolUnitsDelta, &a.LPUnitsDelta); overflow {
		return FeeState{}, errInvalidFees
	}
	var growth int256.Int
	if _, overflow := growth.AddOverflow(&f.FeeGrowth, &a.GrowthDelta); overflow {
		return FeeState{}, errInvalidFees
	}
	// ExecutionFacet._checkedFee requires collateral even for a sub-tick rebate.
	if rebate && (a.ProtocolUnitsDelta.Gt(&f.ProtocolUnits) ||
		(!f.ProtocolWeight.IsZero() && f.ProtocolUnits.IsZero()) ||
		(f.HasFloor && growth.Lt(&f.HighestFloor))) {
		return FeeState{}, errInsufficientRebate
	}
	var err error
	f.TotalUnits, err = adjustUnits(f.TotalUnits, total, rebate)
	if err != nil {
		return FeeState{}, err
	}
	f.ProtocolUnits, err = adjustUnits(f.ProtocolUnits, a.ProtocolUnitsDelta, rebate)
	if err != nil {
		return FeeState{}, err
	}
	f.FeeGrowth = growth
	return f, nil
}
