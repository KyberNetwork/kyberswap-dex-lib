package ekuboob

import (
	"fmt"
	"strings"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func benchBook(b *testing.B, n int) pool.FactoryParams {
	cfg := validMainnetConfig()
	extra := Extra{Tracked: true}
	for i := range n {
		extra.Asks = append(extra.Asks, Level{Level: int32(-204_000 + 3*i), Depth: uint256.NewInt(1e18 + uint64(i))})
		extra.Bids = append(extra.Bids, Level{Level: int32(-204_010 - 3*i), Depth: uint256.NewInt(3e9 + uint64(i))})
	}
	raw, err := json.Marshal(extra)
	require.NoError(b, err)
	t0, t1 := strings.ToLower(mainnetWETHAddr), strings.ToLower(mainnetUSDCAddr)
	static, err := json.Marshal(StaticExtra{Core: cfg.Core, LimitOrders: cfg.LimitOrders, DataFetcher: cfg.DataFetcher, Router: cfg.Router,
		Token0: "0x0000000000000000000000000000000000000000", Token1: t1})
	require.NoError(b, err)
	return pool.FactoryParams{ChainID: cfg.ChainID, EntityPool: entity.Pool{
		Reserves: entity.PoolReserves{"0", "0"}, Tokens: []*entity.PoolToken{{Address: t0}, {Address: t1}},
		StaticExtra: string(static), Extra: string(raw)}}
}

func BenchmarkTake(b *testing.B) {
	sim, err := NewPoolSimulator(benchBook(b, 512))
	require.NoError(b, err)
	for _, n := range []uint64{1, 5, 50, 500} {
		in := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: sim.Info.Tokens[0]}, TokenOut: sim.Info.Tokens[1]}
		var out uint256.Int
		out.SetUint64(3e9*n - 1e9)
		r, err := sim.CalcAmtIn(pool.CalcAmtInParams{TokenAmountOut: pool.TokenAmt{Token: in.TokenOut, Amount: out}, TokenIn: in.TokenAmountIn.Token})
		require.NoError(b, err)
		in.TokenAmountIn = *r.TokenAmountIn
		b.Run(fmt.Sprintf("out/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_, _ = sim.CalcAmtOut(in)
			}
		})
	}
}
