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

	// A sell takes its panda amount from the base reserve, leaving it negative: further sells reject
	// and the reported base reserve is zero.
	sim.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: "0xb", Amount: *uint256.MustFromDecimal("1000000000000000000000")},
		TokenAmountOut: *sell.TokenAmountOut,
	})
	assert.True(t, sim.Info.Reserves[0].IsZero())
	_, err = quote(1, 0, "1000000000000000000000")
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)
}
