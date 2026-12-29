package boltprop_test

import (
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	boltprop "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/bolt-prop"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The router stores simulators through msgpack; the pool address in the meta must survive it.
func TestFactoryAndSerialization(t *testing.T) {
	factory := pool.Factory(boltprop.DexType)
	require.NotNil(t, factory)
	p := entity.Pool{
		Address:  "bolt-prop_0x1111111111111111111111111111111111111111_0x2222222222222222222222222222222222222222",
		Exchange: boltprop.DexType, Type: boltprop.DexType, Timestamp: time.Now().Unix(), BlockNumber: 7,
		Tokens: []*entity.PoolToken{
			{Address: "0x2222222222222222222222222222222222222222", Swappable: true},
			{Address: "0x3333333333333333333333333333333333333333", Swappable: true},
		},
		Reserves:    entity.PoolReserves{"0", "1000"},
		Extra:       `{"l":[[[100,200],[200,390]],null]}`,
		StaticExtra: `{"pools":["0x1111111111111111111111111111111111111111",""]}`,
	}
	sim, err := factory(pool.FactoryParams{EntityPool: p, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.NoError(t, err)
	q := pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: p.Tokens[0].Address, Amount: big.NewInt(150)},
		TokenOut:      p.Tokens[1].Address,
	}
	want, err := testutil.QuoteOut(sim, q)
	require.NoError(t, err)

	encoded, err := msgpack.EncodePoolSimulatorsMap(map[string]pool.IPoolSimulator{p.Address: sim})
	require.NoError(t, err)
	restored, err := msgpack.DecodePoolSimulatorsMap(encoded)
	require.NoError(t, err)
	got, err := testutil.QuoteOut(restored[p.Address], q)
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.Equal(t, sim.GetMetaInfo(p.Tokens[0].Address, p.Tokens[1].Address), restored[p.Address].GetMetaInfo(p.Tokens[0].Address, p.Tokens[1].Address))
	require.Equal(t, boltprop.PoolMeta{BlockNumber: 7, Pool: "0x1111111111111111111111111111111111111111"},
		restored[p.Address].GetMetaInfo(p.Tokens[0].Address, p.Tokens[1].Address))
}
