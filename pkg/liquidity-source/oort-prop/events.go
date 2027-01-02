package oortprop

import (
	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type event struct {
	name          string
	indexed, data words
}

// An aggregate cannot be repaired from one sender's new flag. Re-read
// both permissions and pricing state on a descendant of this block.
func policyChange(log types.Log) bool {
	if len(log.Topics) == 0 {
		return false
	}
	switch log.Topics[0] {
	case pairABI.Events["PriorityGuardExemptionSet"].ID, pairABI.Events["MevTaxExemptionSet"].ID, pairABI.Events["DiamondCut"].ID:
		return true
	}
	return false
}

func decodeEvent(contract *abi.ABI, log types.Log) (event, error) {
	if len(log.Topics) == 0 || policyChange(log) {
		return event{}, errInvalidSnapshot
	}
	def, err := contract.EventByID(log.Topics[0])
	if err != nil {
		return event{}, err
	}
	e := event{name: def.Name}
	var indexed abi.Arguments
	for _, arg := range def.Inputs {
		if arg.Indexed {
			indexed = append(indexed, arg)
		}
	}
	if len(log.Topics) != 1+len(indexed) {
		return event{}, errInvalidSnapshot
	}
	for i := range indexed {
		w, err := decodeWords(indexed[i:i+1], log.Topics[i+1][:])
		if err != nil {
			return event{}, err
		}
		e.indexed = append(e.indexed, w[0])
	}
	args := def.Inputs.NonIndexed()
	switch e.name {
	case "CurveUpdated":
		// The static parameters tuple is the same four words as curve().
		args = pairABI.Methods["curve"].Outputs
	case "FlashGuardSet":
		_, err := args.Unpack(log.Data)
		return e, err
	}
	e.data, err = decodeWords(args, log.Data)
	return e, err
}

func (s *Snapshot) reserves(a, b uint256.Int, sub0, sub1 bool) error {
	var err error
	s.Reserve0, err = adjustUnits(s.Reserve0, a, sub0)
	if err != nil {
		return err
	}
	s.Reserve1, err = adjustUnits(s.Reserve1, b, sub1)
	return err
}

func (s *Snapshot) allocateEvent(fee, swap event) error {
	// PairQuoteMath.getSwapFee uses the already rounded amounts and the
	// price in this receipt. Each product is below 2^192.
	in, out, price := swap.data[0], swap.data[1], swap.data[2]
	if in.IsZero() || out.IsZero() || price.IsZero() {
		return errInvalidFees
	}
	win, wout := s.weightsAt(price.Uint64())
	if swap.indexed[1].IsZero() {
		win, wout = wout, win
	}
	if sub(mul(in, win), mul(out, wout)) != swap.data[3] {
		return errInvalidFees
	}

	return s.allocateFee(fee, int256.Int(swap.data[3]))
}

// A valuation carries the signed fee directly. The projected swap amounts
// may round to zero and do not determine the price paid by the incoming LP.
func (s *Snapshot) allocateValued(fee, valued event) error {
	payment, value, claim := int256.Int(valued.data[1]), int256.Int(valued.data[2]), valued.data[3]
	var credit int256.Int
	if _, overflow := credit.SubOverflow(&payment, &value); overflow || !credit.IsPositive() ||
		claim.IsZero() || claim.Gt((*uint256.Int)(&credit)) {
		return errInvalidFees
	}
	if valued.data[0].IsZero() {
		if fee.name != "" || !value.IsZero() {
			return errInvalidFees
		}
		return nil
	}
	if fee.name != "FeesAllocated" {
		return errInvalidFees
	}
	// A nonzero fee may round to zero units. The converse is impossible.
	if value.IsZero() && (!fee.data[0].IsZero() || !fee.data[1].IsZero() || !fee.data[2].IsZero()) {
		return errInvalidFees
	}
	return s.allocateFee(fee, value)
}

// FeesAllocated carries unsigned unit magnitudes even for rebates. Verify
// the split against the existing LPs before recording a new position.
func (s *Snapshot) allocateFee(fee event, value int256.Int) error {
	a := Allocation{
		FeeValue: value, GrowthDelta: int256.Int(fee.data[0]),
		LPUnitsDelta: fee.data[1], ProtocolUnitsDelta: fee.data[2],
	}
	f := &s.Fees
	if f.TotalShares.IsZero() {
		if !a.GrowthDelta.IsZero() || !a.LPUnitsDelta.IsZero() {
			return errInvalidFees
		}
	} else {
		var ticks, protocol, lp uint256.Int
		ticks.Abs(&fee.data[0])
		lp.Mul(&f.TotalShares, big256.UBasisPoint)
		lp.Sub(&lp, &f.ProtocolWeight)
		if _, overflow := lp.MulOverflow(&lp, &ticks); overflow || lp != a.LPUnitsDelta {
			return errInvalidFees
		}
		if _, overflow := protocol.MulOverflow(&f.ProtocolWeight, &ticks); overflow || protocol != a.ProtocolUnitsDelta {
			return errInvalidFees
		}
	}
	next, err := f.applyAllocation(a)
	if err != nil {
		return err
	}
	s.Fees = next
	return nil
}

// A conversion changes reserves only through the net deposit or withdrawal.
// Mint after allocating the fee, or burn before allocating it on an exit.
func (e *Extra) allocated(events []event) (int, error) {
	if len(events) < 2 {
		return 0, errInvalidFees
	}
	fee, op := events[0], events[1]
	s := &e.Snapshot
	if op.name == "Swap" {
		if err := s.allocateEvent(fee, op); err != nil {
			return 0, err
		}
		if op.indexed[1].IsZero() {
			return 2, s.reserves(op.data[1], op.data[0], true, false)
		}
		return 2, s.reserves(op.data[0], op.data[1], false, true)
	}
	if len(events) < 3 {
		return 0, errInvalidFees
	}
	next := events[2]
	switch {
	case op.name == "Deposited" && next.name == "SingleDepositValued":
		return 3, e.valuedDeposit(fee, op, next)
	case op.name == "Deposited" && next.name == "VirtualSwap" && op.indexed[0] == next.indexed[0]:
		if _, err := op.singleAmount(!next.indexed[1].IsZero()); err != nil {
			return 0, err
		}
		if err := s.allocateEvent(fee, next); err != nil {
			return 0, err
		}
		return 3, e.changePosition(op, true)
	case op.name == "VirtualSwap" && next.name == "Withdrawn" && op.indexed[0] == next.indexed[0]:
		// A zero-for-one conversion pays out token1 on exit.
		if _, err := next.singleAmount(op.indexed[1].IsZero()); err != nil {
			return 0, err
		}
		if err := e.changePosition(next, true); err != nil {
			return 0, err
		}
		return 3, s.allocateEvent(fee, op)
	default:
		return 0, errInvalidFees
	}
}

func (e *Extra) transaction(events []event) error {
	s := &e.Snapshot
	for len(events) > 0 {
		ev := events[0]
		n := 1
		var err error
		switch ev.name {
		case "OracleSet":
			if ev.indexed.address(0) != e.Oracle.Address || ev.indexed.address(1) != e.Oracle.Address {
				return errInvalidSnapshot
			}
		case "CurveUpdated":
			s.Parameters = ev.data.curveParameters()
		case "Paused", "Unpaused":
			s.Pauses.Paused = ev.name == "Paused"
		case "DirectionPaused":
			if ev.indexed[0].IsZero() {
				s.Pauses.OneForZero = !ev.data[0].IsZero()
			} else {
				s.Pauses.ZeroForOne = !ev.data[0].IsZero()
			}
		case "MevTaxConfigured":
			e.MevTaxed = !ev.data[2].IsZero()
		case "LpConfigCreated":
			if !ev.indexed[0].Eq(uint256.NewInt(uint64(len(e.Rates))+1)) ||
				ev.indexed[1].IsZero() || ev.data[0].Uint64() > 10000 {
				return errInvalidFees
			}
			e.Rates = append(e.Rates, uint16(ev.data[0].Uint64()))
		case "ProtocolFunded", "ProtocolWithdrawn":
			burn := ev.name == "ProtocolWithdrawn"
			s.Fees.ProtocolUnits, err = adjustUnits(s.Fees.ProtocolUnits, ev.data[0], burn)
			if err != nil {
				return err
			}
			s.Fees.TotalUnits, err = adjustUnits(s.Fees.TotalUnits, ev.data[0], burn)
			if err != nil {
				return err
			}
			err = s.reserves(ev.data[1], ev.data[2], burn, burn)
		case "Withdrawn", "Deposited":
			if ev.name == "Deposited" && len(events) > 1 && events[1].name == "SingleDepositValued" {
				n, err = 2, e.valuedDeposit(event{}, ev, events[1])
			} else {
				err = e.changePosition(ev, false)
			}
		case "FeesAllocated":
			n, err = e.allocated(events)
		case "Swap", "VirtualSwap", "SingleDepositValued":
			return errInvalidFees
		default:
			// Remaining events only change admin settings or pending withdrawals.
		}
		if err != nil {
			return err
		}
		if err := s.validate(); err != nil {
			return err
		}
		events = events[n:]
	}
	return nil
}
