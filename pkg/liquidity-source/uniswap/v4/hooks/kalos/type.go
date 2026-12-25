package kalos

import (
	"github.com/ethereum/go-ethereum/common"
)

// poolConfigRaw decodes poolConfig(id), field order matching the ABI's outputs.
type poolConfigRaw struct {
	Registered    bool
	Kind          uint8
	FeeSide       uint8
	Preset        uint8
	KalosShareBps uint16
	LaunchToken   common.Address
	BookFrozen    bool
}

// feeParamsResult and feeStateResult are decode targets: go-ethereum unpacks a single tuple output into the first
// field of a struct.
type feeParamsResult struct{ Params feeParamsRaw }

type feeParamsRaw struct {
	MinFeeZeroForOne         uint32
	MaxFeeZeroForOne         uint32
	MinFeeOneForZero         uint32
	MaxFeeOneForZero         uint32
	Dynamic                  bool
	Directional              bool
	FilterPeriod             uint16
	DecayPeriod              uint16
	ReductionFactor          uint16
	VariableFeeControl       uint32
	MaxVolatilityAccumulator uint32
	ResetPeriod              uint16
	ResetTickFilter          uint32
	SameMomentSeconds        uint8
}

type feeStateResult struct{ State feeStateRaw }

type feeStateRaw struct {
	ReferenceTick       int32
	LastTick            int32
	Peak                int32
	VolatilityReference uint32
	LastSwap            uint64
	ResetTime           uint64
	MoveTime            uint64
	PeakTime            uint64
}

func (r *feeParamsRaw) params() FeeParams {
	return FeeParams{
		MinFeeZeroForOne:         r.MinFeeZeroForOne,
		MaxFeeZeroForOne:         r.MaxFeeZeroForOne,
		MinFeeOneForZero:         r.MinFeeOneForZero,
		MaxFeeOneForZero:         r.MaxFeeOneForZero,
		Dynamic:                  r.Dynamic,
		Directional:              r.Directional,
		FilterPeriod:             uint64(r.FilterPeriod),
		DecayPeriod:              uint64(r.DecayPeriod),
		ReductionFactor:          uint64(r.ReductionFactor),
		VariableFeeControl:       uint64(r.VariableFeeControl),
		MaxVolatilityAccumulator: uint64(r.MaxVolatilityAccumulator),
		ResetPeriod:              uint64(r.ResetPeriod),
		ResetTickFilter:          uint64(r.ResetTickFilter),
		SameMomentSeconds:        uint64(r.SameMomentSeconds),
	}
}

func (r *feeStateRaw) state() FeeState {
	return FeeState{
		ReferenceTick:       r.ReferenceTick,
		LastTick:            r.LastTick,
		Peak:                r.Peak,
		VolatilityReference: uint64(r.VolatilityReference),
		LastSwap:            r.LastSwap,
		ResetTime:           r.ResetTime,
		MoveTime:            r.MoveTime,
		PeakTime:            r.PeakTime,
	}
}
