package kalos_test

import (
	"bytes"
	"math/big"
	"testing"

	"github.com/klauspost/compress/snappy"
	"github.com/stretchr/testify/require"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/kalos"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/msgpack"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

func roundTripSims(t *testing.T, sims map[string]pool.IPoolSim) map[string]pool.IPoolSim {
	t.Helper()
	var buf bytes.Buffer
	zw := snappy.NewBufferedWriter(&buf)
	en := msgpack.NewEncoder(zw)
	require.NoError(t, en.Encode(sims))
	require.NoError(t, zw.Close())
	out := make(map[string]pool.IPoolSim)
	de := msgpack.NewDecoder(snappy.NewReader(bytes.NewReader(buf.Bytes())))
	require.NoError(t, de.Decode(&out))
	return out
}

// The simulator quotes every recorded V4Quoter answer to the wei, through the msgpack cache too.
func TestFixture_MatchesV4Quoter(t *testing.T) {
	t.Parallel()
	for _, fp := range kalos.FixturePools(t) {
		sim, err := uniswapv4.NewPoolSimulator(fp.Pool, valueobject.ChainIDElysium)
		require.NoError(t, err)
		require.Equal(t, string(kalos.DexType), sim.GetExchange())
		sims := map[string]pool.IPoolSim{fp.Pool.Address: sim}
		for range 2 {
			sims = roundTripSims(t, sims)
		}
		require.NotEmpty(t, fp.Quotes)
		for _, q := range fp.Quotes {
			// The decoded simulator has lost the indexing clock (an unexported field), so only the original one is
			// compared at the fixture's block time.
			amountIn, _ := new(big.Int).SetString(q.AmountIn, 10)
			res, err := kalos.QuoteOut(sim, fp.Pool, q.ZeroForOne, amountIn)
			require.NoError(t, err)
			require.Equal(t, q.AmountOut, res.TokenAmountOut.Amount.String(), "%s zfo=%v in=%s", fp.Name,
				q.ZeroForOne, q.AmountIn)
			require.Positive(t, res.Gas)
		}
		decoded := sims[fp.Pool.Address]
		require.Equal(t, kalos.DexType, decoded.GetExchange())
		amountIn, _ := new(big.Int).SetString(fp.Quotes[1].AmountIn, 10)
		_, err = kalos.QuoteOut(decoded, fp.Pool, fp.Quotes[1].ZeroForOne, amountIn)
		require.NoError(t, err, "the cached simulator keeps the hook's state")
	}
}
