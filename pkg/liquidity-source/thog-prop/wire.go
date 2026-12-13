package thogprop

import (
	"fmt"

	"github.com/KyberNetwork/msgpack/v5"
	"github.com/KyberNetwork/msgpack/v5/msgpcode"
	"github.com/holiman/uint256"
)

const legacyWireArrayFields = 7

// EncodeMsgpack writes named fields so older Kyber decoders (which still decode
// named maps and skip unknown keys even with SetForceAsArray enabled) can read
// snapshots produced during a mixed-version rollout without losing the pool map.
func (s *PoolSimulator) EncodeMsgpack(enc *msgpack.Encoder) error {
	if s == nil {
		return enc.EncodeNil()
	}
	type wireField struct {
		name  string
		value any
	}
	fields := make([]wireField, 0, 10)
	fields = append(fields,
		wireField{"Info", &s.Info},
		wireField{"staticExtra", &s.staticExtra},
		wireField{"state", &s.state},
		wireField{"capturedAtMs", &s.capturedAtMs},
		wireField{"blockTimeMs", &s.blockTimeMs},
		wireField{"maxSnapshotAgeMs", &s.maxSnapshotAgeMs},
		wireField{"noStaleCheck", &s.noStaleCheck},
	)
	if s.outputBalanceBufferBps != 0 {
		fields = append(fields, wireField{"outputBalanceBufferBps", &s.outputBalanceBufferBps})
	}
	if s.initialBalances != s.state.Balances {
		fields = append(fields, wireField{"initialBalances", &s.initialBalances})
	}
	var zeroBalances [maxTokens]uint256.Int
	if s.extraFreshOutflow != zeroBalances {
		fields = append(fields, wireField{"extraFreshOutflow", &s.extraFreshOutflow})
	}
	if err := enc.EncodeMapLen(len(fields)); err != nil {
		return err
	}
	for _, field := range fields {
		if err := enc.EncodeString(field.name); err != nil {
			return err
		}
		if err := enc.Encode(field.value); err != nil {
			return err
		}
	}
	return nil
}

// DecodeMsgpack accepts both the legacy 7-field positional array (produced by
// pre-headroom versions) and the named-map format written by EncodeMsgpack.
func (s *PoolSimulator) DecodeMsgpack(dec *msgpack.Decoder) error {
	code, err := dec.PeekCode()
	if err != nil {
		return err
	}
	if code == msgpcode.Nil {
		return fmt.Errorf("thog-prop wire: nil simulator")
	}
	var next PoolSimulator
	seenInitialBalances := false
	switch {
	case msgpcode.IsFixedArray(code) || code == msgpcode.Array16 || code == msgpcode.Array32:
		n, err := dec.DecodeArrayLen()
		if err != nil {
			return err
		}
		if n != legacyWireArrayFields {
			return fmt.Errorf("thog-prop wire: unsupported legacy array length %d", n)
		}
		fields := []any{
			&next.Info,
			&next.staticExtra,
			&next.state,
			&next.capturedAtMs,
			&next.blockTimeMs,
			&next.maxSnapshotAgeMs,
			&next.noStaleCheck,
		}
		for _, field := range fields {
			if err := dec.Decode(field); err != nil {
				return err
			}
		}
	case msgpcode.IsFixedMap(code) || code == msgpcode.Map16 || code == msgpcode.Map32:
		n, err := dec.DecodeMapLen()
		if err != nil {
			return err
		}
		seen := make(map[string]bool, n)
		for range n {
			key, err := dec.DecodeString()
			if err != nil {
				return err
			}
			if seen[key] {
				return fmt.Errorf("thog-prop wire: duplicate field %s", key)
			}
			seen[key] = true
			var target any
			switch key {
			case "Info":
				target = &next.Info
			case "staticExtra":
				target = &next.staticExtra
			case "state":
				target = &next.state
			case "capturedAtMs":
				target = &next.capturedAtMs
			case "blockTimeMs":
				target = &next.blockTimeMs
			case "maxSnapshotAgeMs":
				target = &next.maxSnapshotAgeMs
			case "noStaleCheck":
				target = &next.noStaleCheck
			case "outputBalanceBufferBps":
				target = &next.outputBalanceBufferBps
			case "initialBalances":
				seenInitialBalances = true
				target = &next.initialBalances
			case "extraFreshOutflow":
				target = &next.extraFreshOutflow
			default:
				if err := dec.Skip(); err != nil {
					return err
				}
				continue
			}
			if err := dec.Decode(target); err != nil {
				return err
			}
		}
		if !seen["Info"] || !seen["state"] {
			return fmt.Errorf("thog-prop wire: missing required simulator fields")
		}
	default:
		return fmt.Errorf("thog-prop wire: unexpected msgpack code 0x%x", code)
	}
	if next.capturedAtMs < 0 || next.blockTimeMs < 0 || next.maxSnapshotAgeMs < 0 ||
		next.outputBalanceBufferBps < 0 || next.outputBalanceBufferBps >= bpsDenominator {
		return ErrInvalidState
	}
	next.blockTimeMs = defaultMs(next.blockTimeMs, defaultBlockTimeMs)
	next.maxSnapshotAgeMs = defaultMs(next.maxSnapshotAgeMs, defaultMaxSnapshotAgeMs)
	next.outputBalanceBufferBps = defaultMs(next.outputBalanceBufferBps, defaultOutputBalanceBufferBps)
	if !seenInitialBalances {
		next.initialBalances = next.state.Balances
	}
	*s = next
	return nil
}
