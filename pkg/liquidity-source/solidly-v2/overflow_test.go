package solidlyv2

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	velodromev2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/velodrome-v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The chain reverts on these inputs; unchecked math used to wrap and still quote them.
func TestCalcAmtOut_HugeInputErrors(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		static, tokenIn, tokenOut string
		bits                      uint
	}{
		{`{"feePrecision":10000,"decimal0":"0xde0b6b3a7640000","decimal1":"0xf4240","stable":true}`, "a", "b", 109},
		{`{"feePrecision":10000,"decimal0":"0xde0b6b3a7640000","decimal1":"0xf4240","stable":true}`, "b", "a", 241},
		{`{"feePrecision":10000,"decimal0":"0xde0b6b3a7640000","decimal1":"0xf4240","stable":false}`, "b", "a", 201},
	} {
		sim, err := NewPoolSimulator(entity.Pool{
			Reserves:    []string{"1000000000000000000000000", "1000000000000"},
			Tokens:      []*entity.PoolToken{{Address: "a", Decimals: 18}, {Address: "b", Decimals: 6}},
			SwapFee:     0.003,
			Extra:       `{"fee":30}`,
			StaticExtra: c.static,
		})
		require.NoError(t, err)
		amountIn := new(uint256.Int).Lsh(uint256.NewInt(1), c.bits)
		_, err = sim.CalcAmtOut(pool.CalcAmtOutParams{
			TokenAmountIn: pool.TokenAmt{Token: c.tokenIn, Amount: *amountIn.AddUint64(amountIn, 1000000007)},
			TokenOut:      c.tokenOut,
		})
		assert.Error(t, err, "%s %s 2^%d", c.static, c.tokenIn, c.bits)
	}
}

// The pair requires amountOut < reserve, on the stable curve too, and moves the fee of the input out.
func TestCalcAmtIn_PairChecks(t *testing.T) {
	t.Parallel()
	sim, err := NewPoolSimulator(entity.Pool{
		Reserves:    []string{"1000000000000000000000", "1000000000"},
		Tokens:      []*entity.PoolToken{{Address: "a", Decimals: 18}, {Address: "b", Decimals: 6}},
		Extra:       `{"fee":30}`,
		StaticExtra: `{"stable":true,"feePrecision":10000,"decimal0":"1000000000000000000","decimal1":"1000000"}`,
	})
	require.NoError(t, err)

	_, err = sim.CalcAmtIn(pool.CalcAmtInParams{
		TokenIn:        "a",
		TokenAmountOut: pool.TokenAmt{Token: "b", Amount: *uint256.NewInt(1000000000)},
	})
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)

	res, err := sim.CalcAmtIn(pool.CalcAmtInParams{
		TokenIn:        "a",
		TokenAmountOut: pool.TokenAmt{Token: "b", Amount: *uint256.NewInt(5000000)},
	})
	require.NoError(t, err)
	var fee uint256.Int
	fee.Div(fee.Mul(&res.TokenAmountIn.Amount, uint256.NewInt(30)), uint256.NewInt(10000))
	assert.Equal(t, velodromev2.SwapInfo{Fee: fee}, res.SwapInfo)
}
