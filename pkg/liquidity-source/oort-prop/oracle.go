package oortprop

import (
	"encoding/json"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type oracleState struct {
	Address      common.Address `json:"address"`
	Price        uint64         `json:"price"`
	Sequence     uint64         `json:"sequence"`
	UpdatedBlock uint64         `json:"updatedBlock"`
	Movement     uint32         `json:"movementX8"`
	DecayFactor  uint8          `json:"decayFactor"`
	SpreadFactor uint8          `json:"spreadFactor"`
	Delay        uint64         `json:"blockDelay"`
	Margin       uint8          `json:"targetBlockMargin"`
	Reader       bool           `json:"reader"`
	// The pair reverts a non-exempt swap whose priority fee exceeds this.
	PriorityFeeCapWei uint64 `json:"priorityFeeCapWei"`
}

// A stale quote is zero regardless of spread or reader access. Require the
// stored fields explicitly since a later Update only replaces the packed slot.
func (o *oracleState) UnmarshalJSON(data []byte) error {
	var w struct {
		Address                       *common.Address
		Price, Sequence, UpdatedBlock *uint64
		MovementX8                    *uint32
		DecayFactor, SpreadFactor     *uint8
		BlockDelay                    *uint64
		TargetBlockMargin             *uint8
		Reader                        *bool
		PriorityFeeCapWei             *uint64
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	if w.Address == nil || w.Price == nil || w.Sequence == nil || w.UpdatedBlock == nil ||
		w.MovementX8 == nil || w.DecayFactor == nil || w.SpreadFactor == nil ||
		w.BlockDelay == nil || w.TargetBlockMargin == nil || w.Reader == nil || w.PriorityFeeCapWei == nil {
		return errInvalidSnapshot
	}
	*o = oracleState{
		Address: *w.Address, Price: *w.Price, Sequence: *w.Sequence, UpdatedBlock: *w.UpdatedBlock,
		Movement: *w.MovementX8, DecayFactor: *w.DecayFactor, SpreadFactor: *w.SpreadFactor,
		Delay: *w.BlockDelay, Margin: *w.TargetBlockMargin, Reader: *w.Reader,
		PriorityFeeCapWei: *w.PriorityFeeCapWei,
	}
	return nil
}

func (o *oracleState) valid(height uint64) bool {
	return o.Delay > 0 && o.Delay < 1<<48 && o.UpdatedBlock <= height && o.Sequence < 1<<48 && o.Price < 1<<40 && o.Movement < 1<<24 &&
		(o.Sequence != 0 || o.UpdatedBlock == 0 && o.Price == 0) && (o.Price != 0 || o.Movement == 0)
}

// PairOracle._state and Update carry the same slot. Bits 88..135 hold the
// priority fee cap in wei: 0 allows no tip, and no value disables the check.
func (o *oracleState) restore(slot uint256.Int, height uint64, publication bool) error {
	var shifted uint256.Int
	const mask48 = 1<<48 - 1
	price := slot.Uint64() & (1<<40 - 1)
	seq := shifted.Rsh(&slot, 40).Uint64() & mask48
	block := shifted.Rsh(&slot, 136).Uint64() & mask48
	if slot.BitLen() > 224 || uint8(shifted.Rsh(&slot, 216).Uint64()) != o.Margin ||
		(publication && (price == 0 || seq <= o.Sequence || block != height)) {
		return errInvalidSnapshot
	}
	o.Price, o.Sequence, o.UpdatedBlock = price, seq, block
	o.PriorityFeeCapWei = shifted.Rsh(&slot, 88).Uint64() & mask48
	o.Movement = uint32(shifted.Rsh(&slot, 184).Uint64() & (1<<24 - 1))
	o.DecayFactor = uint8(shifted.Rsh(&slot, 208).Uint64())
	if !o.valid(height) {
		return errInvalidSnapshot
	}
	return nil
}

func (o *oracleState) quote(height uint64) OracleQuote {
	if !o.Reader || o.Price == 0 || height < o.UpdatedBlock || height-o.UpdatedBlock >= o.Delay {
		return OracleQuote{}
	}
	movement := max(o.Movement>>8, 650) - 650
	spread := movement * uint32(o.SpreadFactor) >> 8
	return OracleQuote{o.Price, uint16(min(spread, 10000))}
}

// Project time from a chain timestamp, never from callback arrival time.
// Base blocks are 200 ms. Stop routing one block before on-chain expiry.
const baseBlockMs = 200

func (e *Extra) timeAt(block uint64) int64 {
	return e.AnchorMs + (int64(block)-int64(e.AnchorBlock))*baseBlockMs
}

func (e *Extra) updateDeadline() {
	e.ExpiresAtMs = 0
	if e.Oracle.Price != 0 {
		e.ExpiresAtMs = e.timeAt(e.Oracle.UpdatedBlock + e.Oracle.Delay - 1)
	}
}

func (e *Extra) applyOracle(event event, pair common.Address, height, seconds uint64) error {
	o := &e.Oracle
	switch event.name {
	case "Update":
		if err := o.restore(event.data[0], height, true); err != nil {
			return err
		}
		ms := e.timeAt(height)
		if seconds != 0 && seconds < 1<<48 && int64(seconds) != ms/1000 {
			ms = int64(seconds) * 1000
		}
		e.AnchorMs, e.AnchorBlock = ms, height
		e.updateDeadline()
	case "ReaderSet":
		if event.indexed.address(0) == pair {
			o.Reader = event.data[0].Uint64() == 1
		}
	case "SpreadFactorSet":
		o.SpreadFactor = uint8(event.data[0].Uint64())
	case "DecayFactorSet":
		o.DecayFactor = uint8(event.data[0].Uint64())
	case "FreshnessLimitsSet":
		delay, margin := event.data[0].Uint64(), uint8(event.data[1].Uint64())
		if delay == 0 {
			return errInvalidSnapshot
		}
		if delay != o.Delay || margin != o.Margin {
			o.Delay, o.Margin = delay, margin
			o.Price, o.Movement, e.ExpiresAtMs = 0, 0, 0
		}
	}
	return nil
}
