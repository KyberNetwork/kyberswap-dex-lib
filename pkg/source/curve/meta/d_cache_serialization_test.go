package meta_test

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/curve/base"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/curve/meta"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The D cache is not serialized, including a cached error (an error value does not encode): a decoded meta pool
// solves for D per quote and must quote the same, for a solvable state and for one whose D fails.
func TestDCacheAfterMsgpackRoundTrip(t *testing.T) {
	for name, metaReserve0 := range map[string]string{"solvable": "4763102571534863472313821", "zero coin": "0"} {
		t.Run(name, func(t *testing.T) {
			basePool, err := base.NewPoolSimulator(entity.Pool{
				Address: "0xbase", Exchange: "curve", Type: "curve-base",
				Reserves: entity.PoolReserves{"93649867132724477811796755", "92440712316473", "175421309630243",
					"352290453972395231054279357"},
				Tokens: []*entity.PoolToken{{Address: "A"}, {Address: "B"}, {Address: "C"}},
				Extra:  `{"initialA":"5000","futureA":"2000","initialATime":1653559305,"futureATime":1654158027,"swapFee":"1000000","adminFee":"5000000000"}`,
				StaticExtra: `{"lpToken":"LPBase","aPrecision":"1","precisionMultipliers":["1","1000000000000","1000000000000"],` +
					`"rates":["1000000000000000000","1000000000000000000000000000000","1000000000000000000000000000000"]}`,
			})
			require.NoError(t, err)
			sim, err := meta.NewPoolSimulator(entity.Pool{
				Address: "0xmeta", Exchange: "curve", Type: "curve-meta",
				Reserves: entity.PoolReserves{metaReserve0, "15272752439110430673281", "0"},
				Tokens:   []*entity.PoolToken{{Address: "Am"}, {Address: "Bm"}},
				Extra:    `{"initialA":"10000","futureA":"25000","initialATime":1649327847,"futureATime":1649925962,"swapFee":"4000000","adminFee":"0"}`,
				StaticExtra: `{"lpToken":"LPMeta","basePool":"0xbase","rateMultiplier":"1000000000000000000",` +
					`"aPrecision":"100","underlyingTokens":["0x1","0x2","0x3","0x4"],"precisionMultipliers":["1","1"],"rates":["",""]}`,
			}, map[string]pool.IPoolSim{"0xbase": basePool})
			require.NoError(t, err)
			encoded, err := msgpack.EncodePoolSimulatorsMap(map[string]pool.IPoolSimulator{"0xmeta": sim})
			require.NoError(t, err)
			sims, err := msgpack.DecodePoolSimulatorsMap(encoded)
			require.NoError(t, err)
			decoded := sims["0xmeta"]

			for _, pair := range [][2]string{{"Am", "Bm"}, {"Bm", "Am"}, {"Am", "A"}, {"B", "Am"}} {
				in := pool.TokenAmount{Token: pair[0], Amount: big.NewInt(1e15)}
				want, wantErr := testutil.CalcAmountOutNative(sim, in, pair[1], nil)
				got, gotErr := testutil.CalcAmountOutNative(decoded, in, pair[1], nil)
				if wantErr != nil {
					require.EqualError(t, gotErr, wantErr.Error())
					continue
				}
				require.NoError(t, gotErr)
				require.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount)
				require.Equal(t, want.Fee.Amount, got.Fee.Amount)
			}
		})
	}
}
