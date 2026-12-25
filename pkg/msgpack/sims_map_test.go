package msgpack

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	genericSimpleRate "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/generic-simple-rate"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func TestEncodePoolSimsMap(t *testing.T) {
	sim, err := genericSimpleRate.NewPoolSimulator(entity.Pool{
		Address: "0xsim", Exchange: "mkr-sky", Type: "mkr-sky",
		Tokens:   []*entity.PoolToken{{Address: "0xa", Swappable: true}, {Address: "0xb", Swappable: true}},
		Reserves: []string{"0", "0"},
		Extra:    `{"rate":24000,"rateUnit":1,"isRateInversed":true}`,
	})
	require.NoError(t, err)
	want := map[string]pool.IPoolSim{"sim": sim, "nil": nil}

	encoded, err := EncodePoolSimsMap(want)
	require.NoError(t, err)
	got, err := DecodePoolSimsMap(encoded)
	require.NoError(t, err)
	require.Equal(t, want, got)
}
