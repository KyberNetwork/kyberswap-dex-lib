package xtrahype_test

import (
	"math/big"
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/xtrahype"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// testdata/pools.json: the live XtraHook and XlpHlFeed code at their live addresses, on a v4-core v4.0.0
// PoolManager, the USDC/WHYPE pool with five positions, swapped exact-in through PoolSwapTest and reverted, in four
// states: reference at the pool's price, below it, above it, and expired. amountOut is what the PoolManager paid.
type fixturePool struct {
	Name   string      `json:"name"`
	Pool   entity.Pool `json:"pool"`
	Quotes []struct {
		ZeroForOne bool   `json:"zeroForOne"`
		AmountIn   string `json:"amountIn"`
		AmountOut  string `json:"amountOut"`
		Fee        uint32 `json:"fee"`
	} `json:"quotes"`
}

func TestFixture_MatchesPoolManager(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/pools.json")
	require.NoError(t, err)
	var pools []fixturePool
	require.NoError(t, json.Unmarshal(raw, &pools))
	require.Len(t, pools, 4)
	for _, fp := range pools {
		sim, err := uniswapv4.NewPoolSimulator(fp.Pool, valueobject.ChainIDElysium)
		require.NoError(t, err)
		require.Equal(t, string(xtrahype.DexType), sim.GetExchange())
		for _, q := range fp.Quotes {
			amountIn, _ := new(big.Int).SetString(q.AmountIn, 10)
			res, err := quote(sim, fp.Pool, q.ZeroForOne, amountIn)
			require.NoError(t, err, "%s zfo=%v in=%s", fp.Name, q.ZeroForOne, q.AmountIn)
			require.Equal(t, q.AmountOut, res.TokenAmountOut.Amount.String(), "%s zfo=%v in=%s fee=%d", fp.Name,
				q.ZeroForOne, q.AmountIn, q.Fee)
			require.Positive(t, res.Gas)
		}

		// the msgpack cache keeps the hook's state (it loses only the indexing clock, so stay inside the expiry)
		sims := map[string]pool.IPoolSimulator{fp.Pool.Address: sim}
		encoded, err := msgpack.EncodePoolSimulatorsMap(sims)
		require.NoError(t, err)
		sims, err = msgpack.DecodePoolSimulatorsMap(encoded)
		require.NoError(t, err)
		require.Equal(t, string(xtrahype.DexType), sims[fp.Pool.Address].GetExchange())
	}
}

func quote(sim pool.IPoolSimulator, p entity.Pool, zeroForOne bool, amountIn *big.Int) (*pool.CalcAmountOutResult,
	error) {
	in, out := p.Tokens[1].Address, p.Tokens[0].Address
	if zeroForOne {
		in, out = out, in
	}
	return sim.CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: in, Amount: amountIn}, TokenOut: out})
}
