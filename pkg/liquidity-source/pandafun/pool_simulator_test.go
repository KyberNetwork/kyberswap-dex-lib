package pandafun

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// Expected values come from the math/big implementation this one replaced.
func TestCalcAmtOut(t *testing.T) {
	sim, err := NewPoolSimulator(entity.Pool{
		Tokens:   []*entity.PoolToken{{Address: "0xa"}, {Address: "0xb"}},
		Reserves: entity.PoolReserves{"10000000000000000000", "25000000000000000000000"},
		Extra: `{"minTradeSize":1000000000000000,"amountInBuyRemainingTokens":50000000000000000000,` +
			`"liquidity":1000000000000000000000000000000000000000,"buyFee":100,"sellFee":200,` +
			`"sqrtPa":10000000000000000,"sqrtPb":40000000000000000}`,
	})
	require.NoError(t, err)

	quote := func(in, out int, amount string) (*pool.CalcAmtOutResult, error) {
		return sim.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: sim.Info.Tokens[in], Amount: *uint256.MustFromDecimal(amount)},
			TokenOut:      sim.Info.Tokens[out],
		})
	}

	buy, err := quote(0, 1, "1000000000000000000")
	require.NoError(t, err)
	assert.Equal(t, "2358265840876607908527", buy.TokenAmountOut.Amount.Dec())

	sell, err := quote(1, 0, "1000000000000000000000")
	require.NoError(t, err)
	assert.Equal(t, "384313725490196040", sell.TokenAmountOut.Amount.Dec())

	_, err = quote(0, 1, "50000000000000000001")
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)
	_, err = quote(0, 1, "1")
	assert.ErrorIs(t, err, ErrTradeBelowMin)

	// The gross base amount leaves the reserve and only the fee-free input enters it, so each quote after a swap
	// starts from the reserves the pool really has.
	reserves := func() []string {
		return []string{sim.Info.Reserves[0].Dec(), sim.Info.Reserves[1].Dec()}
	}
	sim.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: "0xb", Amount: *uint256.MustFromDecimal("1000000000000000000000")},
		TokenAmountOut: *sell.TokenAmountOut, SwapInfo: sell.SwapInfo,
	})
	assert.Equal(t, []string{"9607843137254902000", "26000000000000000000000"}, reserves()) // - out/(1-2%)

	buy, err = quote(0, 1, "1000000000000000000")
	require.NoError(t, err)
	sim.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: "0xa", Amount: *uint256.MustFromDecimal("1000000000000000000")},
		TokenAmountOut: *buy.TokenAmountOut, SwapInfo: buy.SwapInfo,
	})
	assert.Equal(t, "10597843137254902000", reserves()[0]) // + in*(1-1%)
	_, err = quote(1, 0, "1000000000000000000000")
	assert.NoError(t, err)
}
