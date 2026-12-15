package efficientprop

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/swaplimit"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func calcIn(sim pool.IPoolExactOutSimulator, out *big.Int) (*pool.CalcAmountInResult, error) {
	return sim.CalcAmountIn(pool.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: simUSDC, Amount: out}, TokenIn: simWETH})
}

func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	_, ok := pool.CanCalcAmountIn[DexType]
	require.True(t, ok, "the router sees the exact-out simulator")
	testutil.TestCalcAmountIn(t, mustSim(t, simLadders()))
}

// The route needs the least input that pays the wanted output, and the unfilled rest past the ladder: a taker that
// pays more than the quote wants, or is told a size fills that the door refuses, loses money.
func TestCalcAmountInIsTheLeastInputThatPays(t *testing.T) {
	sim := mustSim(t, simLadders())
	for _, tc := range []struct{ out, in string }{
		{"1", "100000000000000000"},           // under the first point: the listing's minimum fill
		{"300000000", "100000000000000000"},   // exactly the first point
		{"300000001", "100000000333333334"},   // a chord, one unit past the first point's output
		{"3000000000", "1000000000000000000"}, // exactly a sampled point
		{"8991000000", "3000000000000000000"}, // the last point
	} {
		res, err := calcIn(sim, bi(tc.out))
		require.NoError(t, err, tc.out)
		assert.Nil(t, res.RemainingTokenAmountOut, tc.out)
		assert.Equal(t, tc.in, res.TokenAmountIn.Amount.String(), tc.out)
		got, err := calc(sim, simWETH, simUSDC, res.TokenAmountIn.Amount, nil)
		require.NoError(t, err)
		assert.GreaterOrEqual(t, got.TokenAmountOut.Amount.Cmp(bi(tc.out)), 0, "it pays the wanted output")
		less := new(big.Int).Sub(res.TokenAmountIn.Amount, big.NewInt(1))
		if less.Cmp(bi("100000000000000000")) >= 0 {
			got, err = calc(sim, simWETH, simUSDC, less, nil)
			require.NoError(t, err)
			assert.Negative(t, got.TokenAmountOut.Amount.Cmp(bi(tc.out)), "one wei less pays short: %s", tc.out)
		}
		assert.Equal(t, got.Gas, res.Gas)
	}

	res, err := calcIn(sim, bi("9000000000"))
	require.NoError(t, err)
	assert.Equal(t, "3000000000000000000", res.TokenAmountIn.Amount.String(), "the last point is the most one fill takes")
	assert.Equal(t, "9000000", res.RemainingTokenAmountOut.Amount.String(), "the rest no fill pays")
}

// A credit listing's step pays nothing: wanting output past its last custody point costs the first routed size, and
// wanting less costs a custody size, never one inside the step.
func TestCalcAmountInAcrossTheCreditStep(t *testing.T) {
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: creditPool(t, 2, nil)})
	require.NoError(t, err)
	for _, tc := range []struct{ out, in string }{
		{"2000000000", "666666666666666667"}, // inside the custody
		{"3000000000", "1000000000000000000"},
		{"3000000001", "2000000000000000000"}, // past the custody's last point: the first routed size
		{"5997000000", "2000000000000000000"},
	} {
		res, err := calcIn(sim, bi(tc.out))
		require.NoError(t, err, tc.out)
		assert.Equal(t, tc.in, res.TokenAmountIn.Amount.String(), tc.out)
		assert.Nil(t, res.RemainingTokenAmountOut)
	}
	routed, err := calcIn(sim, bi("4000000000"))
	require.NoError(t, err)
	assert.Equal(t, int64(610_501), routed.Gas, "the route's gas, as the quote charges it")
	custody, err := calcIn(sim, bi("2000000000"))
	require.NoError(t, err)
	assert.Equal(t, int64(171_000), custody.Gas)
}

// A fill another listing's quote took off the pool's room is not available again: the limit rules the inverse.
func TestCalcAmountInHonoursTheLimit(t *testing.T) {
	sim := mustSim(t, simLadders())
	lim := swaplimit.NewInventory("", map[string]*big.Int{sim.limitKey(1): big.NewInt(1000e6)})
	res, err := sim.CalcAmountIn(pool.CalcAmountInParams{TokenIn: simWETH, Limit: lim,
		TokenAmountOut: pool.TokenAmount{Token: simUSDC, Amount: big.NewInt(900e6)}})
	require.NoError(t, err)
	_, err = calc(sim, simWETH, simUSDC, res.TokenAmountIn.Amount, lim)
	require.NoError(t, err)
	res, err = sim.CalcAmountIn(pool.CalcAmountInParams{TokenIn: simWETH, Limit: lim,
		TokenAmountOut: pool.TokenAmount{Token: simUSDC, Amount: big.NewInt(2000e6)}})
	require.NoError(t, err)
	require.NotNil(t, res.RemainingTokenAmountOut, "past the pool's room the rest is unfilled")
	assert.Equal(t, 1, res.RemainingTokenAmountOut.Amount.Sign())
}
