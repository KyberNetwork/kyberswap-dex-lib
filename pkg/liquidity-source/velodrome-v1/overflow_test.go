package velodromev1

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The chain reverts on these inputs; unchecked math used to wrap and still quote them.
func TestCalcAmtOut_HugeInputErrors(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		static, tokenIn, tokenOut string
		bits                      uint
	}{
		{`{"feePrecision":10000,"stable":true}`, "a", "b", 100},
		{`{"feePrecision":10000,"stable":true}`, "b", "a", 201},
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

// The inverse works on scaled amounts and can fall short by many units of an 18-decimal token. The result must still
// buy amountOut in the forward quote.
func TestCalcAmtIn_CoversAmountOut(t *testing.T) {
	t.Parallel()
	sim, err := NewPoolSimulator(entity.Pool{
		Reserves:    []string{"7485989", "6923792052052232488"},
		Tokens:      []*entity.PoolToken{{Address: "a", Decimals: 6}, {Address: "b", Decimals: 18}},
		Extra:       `{"fee":1}`,
		StaticExtra: `{"stable":true,"feePrecision":10000}`,
	})
	require.NoError(t, err)
	amountOut := uint256.NewInt(7485845)
	res, err := sim.CalcAmtIn(pool.CalcAmtInParams{TokenIn: "b", TokenAmountOut: pool.TokenAmt{Token: "a", Amount: *amountOut}})
	require.NoError(t, err)
	out, err := sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: *res.TokenAmountIn, TokenOut: "a"})
	require.NoError(t, err)
	assert.False(t, out.TokenAmountOut.Amount.Lt(amountOut), out.TokenAmountOut.Amount.Dec())
}
