package machima

import (
	"context"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// machima embeds the uniswap-v3 simulator and taxes its swaps in CalcAmtOut, so it inherits a CalcAmtOuts that knows
// nothing of the tax: pool.CalcAmtOuts must see that and quote it by CalcAmtOut, tax included.
func TestCalcAmtOutsUsesTaxedCalcAmtOut(t *testing.T) {
	sim := newSim(t, func(e *Extra) {
		e.HasTax, e.BuyTaxBps, e.SellTaxBps = true, 500, 300
	})
	require.NotEqual(t, pool.IPoolSim(sim), sim.MultiAmtOutSimulator())
	amounts := []uint256.Int{*uint256.NewInt(1e12), *uint256.NewInt(1e15), *uint256.NewInt(1e16)}
	for _, d := range [][2]string{{wethAddr, tokenAddr}, {tokenAddr, wethAddr}} {
		quotes, err := pool.CalcAmtOuts(context.Background(), sim, d[0], d[1], nil, amounts)
		require.NoError(t, err)
		inherited, err := sim.CalcAmtOuts(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: d[0]}, TokenOut: d[1]}, amounts)
		require.NoError(t, err)
		differ := 0
		for i, a := range amounts {
			want, werr := sim.CalcAmtOut(pool.CalcAmtOutParams{
				TokenAmountIn: pool.TokenAmt{Token: d[0], Amount: a}, TokenOut: d[1]})
			require.NoError(t, werr)
			require.NoError(t, quotes[i].Err)
			require.Equal(t, want.TokenAmountOut.Amount, quotes[i].Result.TokenAmountOut.Amount)
			if inherited[i].Err != nil || !inherited[i].Result.TokenAmountOut.Amount.Eq(&want.TokenAmountOut.Amount) {
				differ++
			}
		}
		require.Positive(t, differ, "the taxed quotes differ from the inherited untaxed ones")
	}
}
