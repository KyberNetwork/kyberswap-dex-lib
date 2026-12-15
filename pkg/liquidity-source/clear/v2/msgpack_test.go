package clearv2_test

import (
	"math/big"
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	clearv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/clear/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The router ships simulators between services via msgpack: a decoded meta reserve must still reach
// its base reserve (shared pointer, unexported fields) and quote as the original does.
func TestMsgpackRoundTrip(t *testing.T) {
	load := func(file string) entity.Pool {
		raw, err := os.ReadFile(file)
		require.NoError(t, err)
		var eps []entity.Pool
		require.NoError(t, json.Unmarshal(raw, &eps))
		return eps[0]
	}
	base, err := clearv2.NewPoolSimulator(pool.FactoryParams{EntityPool: load("testdata/base_par.json")})
	require.NoError(t, err)
	meta, err := clearv2.NewPoolSimulator(pool.FactoryParams{EntityPool: load("testdata/meta_rev.json"),
		BasePoolMap: map[string]pool.IPoolSimulator{base.GetAddress(): base}})
	require.NoError(t, err)

	enc, err := msgpack.EncodePoolSimulatorsMap(map[string]pool.IPoolSimulator{"base": base, "meta": meta})
	require.NoError(t, err)
	dec, err := msgpack.DecodePoolSimulatorsMap(enc)
	require.NoError(t, err)

	const bLP, usdg = "0xd1b4d7f6f651c13b687a22fc97b718aad3a0e41d", "0xe343167631d89b6ffc58b88d6b7fb0228795491d"
	for _, tc := range []struct{ id, in, out string }{{"meta", bLP, usdg}, {"base", "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", "0xdac17f958d2ee523a2206206994597c13d831ec7"}} {
		in := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: tc.in, Amount: big.NewInt(1e6)}, TokenOut: tc.out}
		if tc.id == "meta" {
			in.TokenAmountIn.Amount = big.NewInt(1e18)
		}
		want, err := map[string]pool.IPoolSimulator{"base": base, "meta": meta}[tc.id].CalcAmountOut(in)
		require.NoError(t, err)
		got, err := dec[tc.id].CalcAmountOut(in)
		require.NoError(t, err, tc.id)
		require.Equal(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount, tc.id)
	}
}
