package msgpack

import (
	"math/big"
	"testing"

	"github.com/KyberNetwork/msgpack/v5"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	genericSimpleRate "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/generic-simple-rate"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// legacySim stands for a big.Int simulator of a library that builds on this one.
type legacySim struct {
	pool.Pool
	Extra string
}

func (*legacySim) UpdateBalance(pool.UpdateBalanceParams) {}
func (*legacySim) GetMetaInfo(_, _ string) any            { return nil }

func TestEncodePoolSimsMapMixed(t *testing.T) {
	require.NoError(t, msgpack.RegisterConcreteType(&legacySim{}))
	legacy := &legacySim{Pool: pool.Pool{Info: pool.PoolInfo{Address: "0xlegacy", Exchange: "legacy", Type: "legacy",
		Tokens: []string{"0xa", "0xb"}, Reserves: []*big.Int{big.NewInt(1), big.NewInt(2)}}}, Extra: "state"}

	native, err := genericSimpleRate.NewPoolSimulator(entity.Pool{
		Address: "0xnative", Exchange: "mkr-sky", Type: "mkr-sky",
		Tokens:   []*entity.PoolToken{{Address: "0xa", Swappable: true}, {Address: "0xb", Swappable: true}},
		Reserves: []string{"0", "0"},
		Extra:    `{"rate":24000,"rateUnit":1,"isRateInversed":true}`,
	})
	require.NoError(t, err)

	encoded, err := EncodePoolSimsMap(map[string]pool.IPoolSim{
		"legacy": pool.AsIPoolSim(legacy),
		"native": native,
	})
	require.NoError(t, err)
	decoded, err := DecodePoolSimsMap(encoded)
	require.NoError(t, err)
	require.Equal(t, legacy.GetExchange(), decoded["legacy"].GetExchange())
	require.Equal(t, native.GetExchange(), decoded["native"].GetExchange())

	legacyRaw, ok := pool.UnwrapPoolSim(decoded["legacy"]).(*legacySim)
	require.True(t, ok, "legacy simulators are re-wrapped and can be unwrapped")
	require.Equal(t, legacy, legacyRaw)
	_, ok = decoded["native"].(*genericSimpleRate.PoolSimulator)
	require.True(t, ok, "native simulators stay native")
}
