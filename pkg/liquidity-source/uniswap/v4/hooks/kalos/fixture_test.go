package kalos_test

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4/hooks/kalos"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// The simulator quotes every recorded V4Quoter answer to the wei.
func TestFixture_MatchesV4Quoter(t *testing.T) {
	t.Parallel()
	for _, fp := range kalos.FixturePools(t) {
		sim, err := uniswapv4.NewPoolSimulator(fp.Pool, valueobject.ChainIDElysium)
		require.NoError(t, err)
		require.Equal(t, string(kalos.DexType), sim.GetExchange())
		require.NotEmpty(t, fp.Quotes)
		for _, q := range fp.Quotes {
			amountIn, _ := new(big.Int).SetString(q.AmountIn, 10)
			res, err := kalos.QuoteOut(sim, fp.Pool, q.ZeroForOne, amountIn)
			require.NoError(t, err)
			require.Equal(t, q.AmountOut, res.TokenAmountOut.Amount.String(), "%s zfo=%v in=%s", fp.Name,
				q.ZeroForOne, q.AmountIn)
			require.Positive(t, res.Gas)
		}
	}
}
