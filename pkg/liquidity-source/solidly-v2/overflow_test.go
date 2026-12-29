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

// Two swaps of the Sonic shadow-legacy pair 0x019058fa4e92b77e75f6ddaf8fbbfc67f3ff0097 in block 84711645: it keeps
// the whole fee, so the reserve grows by the full input. The other exchanges move the fee out.
func TestUpdateState_ShadowLegacyKeepsFee(t *testing.T) {
	t.Parallel()
	in := pool.TokenAmt{Token: "b", Amount: *uint256.MustFromDecimal("144626404118577313244")}
	for exchange, want := range map[string]string{
		"shadow-legacy": "30285502170763763611655",
		"solidly-v2":    "30284779038743170725089", // less 0.5% of the input
	} {
		p := entity.Pool{
			Exchange:    exchange,
			Reserves:    []string{"1833269000385255055048", "30140875766645186298411"},
			Tokens:      []*entity.PoolToken{{Address: "a", Decimals: 18}, {Address: "b", Decimals: 18}},
			Extra:       `{"fee":5000}`,
			StaticExtra: `{"feePrecision":1000000,"decimal0":"1000000000000000000","decimal1":"1000000000000000000"}`,
		}
		sim, err := NewPoolSimulator(p)
		require.NoError(t, err)
		res, err := sim.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: in, TokenOut: "a"})
		require.NoError(t, err)
		assert.Equal(t, "8711089073945167760", res.TokenAmountOut.Amount.Dec()) // the swap took 1 wei less
		sim.UpdateState(pool.UpdateStateParams{TokenAmountIn: in, TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})
		assert.Equal(t, want, sim.Info.Reserves[1].Dec(), exchange)

		// exact out
		sim, err = NewPoolSimulator(p)
		require.NoError(t, err)
		resIn, err := sim.CalcAmtIn(pool.CalcAmtInParams{TokenAmountOut: *res.TokenAmountOut, TokenIn: "b"})
		require.NoError(t, err)
		sim.UpdateState(pool.UpdateStateParams{TokenAmountIn: *resIn.TokenAmountIn, TokenAmountOut: *res.TokenAmountOut,
			SwapInfo: resIn.SwapInfo})
		grown := new(uint256.Int).Sub(&sim.Info.Reserves[1], uint256.MustFromDecimal(p.Reserves[1]))
		assert.Equal(t, exchange == "shadow-legacy", grown.Eq(&resIn.TokenAmountIn.Amount), exchange)
	}
}
