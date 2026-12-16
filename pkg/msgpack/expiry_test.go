package msgpack

import (
	"bytes"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// legacyPool is pool.Pool as it was before it held an expiry.
type legacyPool struct {
	Info pool.PoolInfo
}

// The expiry must stay out of the positional encoding, so snapshots keep their layout both ways.
func TestPoolExpiryKeepsLayout(t *testing.T) {
	info := pool.PoolInfo{Address: "0xpool", Tokens: []string{"0xa", "0xb"}, Reserves: []*big.Int{big.NewInt(1), big.NewInt(2)}}
	p := pool.Pool{Info: info}
	p.SetExpiresAt(time.Unix(1_700_000_000, 0))

	encode := func(v any) []byte {
		var buf bytes.Buffer
		en := NewEncoder(&buf)
		defer PutEncoder(en)
		require.NoError(t, en.Encode(v))
		return buf.Bytes()
	}
	encoded := encode(&p)
	require.Equal(t, encode(&legacyPool{Info: info}), encoded)

	var decoded pool.Pool
	de := NewDecoder(bytes.NewReader(encoded))
	defer PutDecoder(de)
	require.NoError(t, de.Decode(&decoded))
	require.Equal(t, info, decoded.Info)
	require.True(t, decoded.ExpiresAt().IsZero(), "a decoded simulator never expires")
}
