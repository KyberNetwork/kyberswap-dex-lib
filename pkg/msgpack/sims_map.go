package msgpack

import (
	"bytes"

	"github.com/klauspost/compress/snappy"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// EncodePoolSimsMap encodes a map from pool ID to IPoolSim with Snappy compression.
func EncodePoolSimsMap(poolsMap map[string]pool.IPoolSim) ([]byte, error) {
	var buf bytes.Buffer
	zw := snappy.NewBufferedWriter(&buf)
	en := NewEncoder(zw)
	err := en.Encode(poolsMap)
	PutEncoder(en)
	if err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DecodePoolSimsMap decodes a map produced by EncodePoolSimsMap.
func DecodePoolSimsMap(encoded []byte) (map[string]pool.IPoolSim, error) {
	var sims map[string]pool.IPoolSim
	de := NewDecoder(snappy.NewReader(bytes.NewReader(encoded)))
	err := de.Decode(&sims)
	PutDecoder(de)
	return sims, err
}
