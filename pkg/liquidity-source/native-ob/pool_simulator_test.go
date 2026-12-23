package nativeob

import (
	"math/big"
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// testdata/pool.json is mainnet market 1 (WETH/USDT, pool and batch orders) at block 26690836. The expected
// amounts below were returned by OloRouter.swap at that block.
func newSim(t *testing.T) *PoolSimulator {
	data, err := os.ReadFile("testdata/pool.json")
	require.NoError(t, err)
	var p entity.Pool
	require.NoError(t, json.Unmarshal(data, &p))
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	return sim
}

func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountOut(t, newSim(t), map[int]map[int]map[string]string{
		0: {1: {
			"11880138176000":      "18086",
			"69883165741176470":   "106390829",
			"2376027635200000000": "", // past the book
		}},
		1: {0: {
			"733":       "478900000000",
			"4314943":   "2822097600000000",
			"146708088": "", // past the book
		}},
	})
}

func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountIn(t, newSim(t))
}

// A second quote after UpdateBalance must fill what the first left, not the same orders again.
func TestPoolSimulator_UpdateBalance(t *testing.T) {
	t.Parallel()
	sim := newSim(t)
	tokens := sim.GetTokens()
	quote := func(s pool.IPoolSimulator, amount int64) *pool.CalcAmountOutResult {
		res, err := s.(pool.ILegacyCalcAmountOut).CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: tokens[1], Amount: big.NewInt(amount)}, TokenOut: tokens[0]})
		require.NoError(t, err)
		return res
	}

	clone := sim.CloneState()
	first := quote(clone, 20_000_000)
	clone.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: first.SwapInfo})
	second := quote(clone, 20_000_000)

	whole := quote(sim, 40_000_000).TokenAmountOut.Amount
	sum := new(big.Int).Add(first.TokenAmountOut.Amount, second.TokenAmountOut.Amount)
	assert.InEpsilon(t, whole.Int64(), sum.Int64(), 1e-6)
	assert.Equal(t, first.TokenAmountOut.Amount, quote(sim, 20_000_000).TokenAmountOut.Amount, "clone leaked")
}
