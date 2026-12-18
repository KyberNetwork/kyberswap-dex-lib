package msgpack

import (
	"bytes"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/klauspost/compress/snappy"
)

// poolSimsMap separates native IPoolSim values from legacy IPoolSimulator values so each side
// encodes with a concrete registered type, then re-wraps legacy simulators on decode.
type poolSimsMap struct {
	Native map[string]pool.IPoolSim
	Legacy map[string]pool.IPoolSimulator
}

// EncodePoolSimsMap encodes a mixed map of native and legacy simulators with Snappy compression.
func EncodePoolSimsMap(poolsMap map[string]pool.IPoolSim) ([]byte, error) {
	sims := poolSimsMap{
		Native: make(map[string]pool.IPoolSim),
		Legacy: make(map[string]pool.IPoolSimulator),
	}
	for id, sim := range poolsMap {
		if sim == nil {
			sims.Native[id] = nil
			continue
		}
		raw := pool.UnwrapPoolSim(sim)
		if native, ok := raw.(pool.IPoolSim); ok {
			sims.Native[id] = native
		} else if legacy, ok := raw.(pool.IPoolSimulator); ok {
			sims.Legacy[id] = legacy
		} else {
			return nil, pool.ErrInvalidLegacyAmount
		}
	}
	var buf bytes.Buffer
	zw := snappy.NewBufferedWriter(&buf)
	en := NewEncoder(zw)
	err := en.Encode(sims)
	PutEncoder(en)
	if err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DecodePoolSimsMap decodes a mixed map produced by EncodePoolSimsMap, wrapping legacy simulators
// with pool.AsIPoolSim.
func DecodePoolSimsMap(encoded []byte) (map[string]pool.IPoolSim, error) {
	var sims poolSimsMap
	de := NewDecoder(snappy.NewReader(bytes.NewReader(encoded)))
	err := de.Decode(&sims)
	PutDecoder(de)
	if err != nil {
		return nil, err
	}
	out := make(map[string]pool.IPoolSim, len(sims.Native)+len(sims.Legacy))
	for id, sim := range sims.Native {
		out[id] = sim
	}
	for id, sim := range sims.Legacy {
		out[id] = pool.AsIPoolSim(sim)
	}
	return out, nil
}
