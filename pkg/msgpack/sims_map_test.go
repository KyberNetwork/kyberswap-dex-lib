package msgpack

import (
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	genericSimpleRate "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/generic-simple-rate"
	spireprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/spire-prop"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func TestEncodePoolSimsMapMixed(t *testing.T) {
	raw, err := os.ReadFile("../liquidity-source/spire-prop/testdata/base-fixture.json")
	require.NoError(t, err)
	var fixture []struct{ Pool entity.Pool }
	require.NoError(t, json.Unmarshal(raw, &fixture))
	legacy, err := spireprop.NewPoolSimulator(pool.FactoryParams{EntityPool: fixture[0].Pool})
	require.NoError(t, err)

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

	legacyRaw, ok := pool.UnwrapPoolSim(decoded["legacy"]).(*spireprop.PoolSimulator)
	require.True(t, ok, "legacy simulators are re-wrapped and can be unwrapped")
	require.Equal(t, legacy.CalculateLimit(), legacyRaw.CalculateLimit())
	_, ok = decoded["native"].(*genericSimpleRate.PoolSimulator)
	require.True(t, ok, "native simulators stay native")
}
