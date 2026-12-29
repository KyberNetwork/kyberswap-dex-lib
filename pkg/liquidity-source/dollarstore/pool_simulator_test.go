package dollarstore

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// hub USDC (6) and USDS (18), spoke USDG (6): hub has 3 USDC and 2 USDS, the spoke 5 DLRS units of exit
const fixture = `{"address":"0xpool","type":"dollarstore","reserves":["3000000","2000000000000000000","0"],
"tokens":[{"address":"usdc"},{"address":"usds"},{"address":"usdg"}],
"extra":"{\"scales\":[1,1000000000000,1],\"spokes\":[0,0,1],\"limits\":[[\"0\",\"2000000\",\"0\"],[\"3000000\",\"0\",\"0\"],[\"3000000\",\"2000000\",\"0\"]],\"queues\":[[\"0\",\"0\",\"0\"],[\"0\",\"0\",\"0\"],[\"0\",\"0\",\"0\"]]}"}`

func newSim(t *testing.T) *PoolSimulator {
	var p entity.Pool
	require.NoError(t, json.Unmarshal([]byte(fixture), &p))
	s, err := NewPoolSimulator(p)
	require.NoError(t, err)
	return s
}

func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountOut(t, newSim(t), map[int]map[int]map[string]string{
		0: {1: {"1000000": "1000000000000000000", "2000001": ""}, 2: {"1": ""}},
		1: {0: {"1000000000000": "1", "999999999999": "", "1000000000000999999": "1000000"}},
		2: {0: {"3000000": "3000000", "3000001": ""}},
	})
}

func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	s := newSim(t)
	// every route needs liquidity here; an empty one has no amountIn to check
	s.Limits[0][2].SetUint64(4000000)
	s.Limits[1][2].SetUint64(4000000)
	testutil.TestCalcAmountIn(t, s)
}

func TestPoolSimulator_Dust(t *testing.T) {
	t.Parallel()
	res, err := newSim(t).CalcAmountOut(pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: "usds", Amount: big.NewInt(1000000000000999999)}, TokenOut: "usdc"})
	require.NoError(t, err)
	assert.Equal(t, "999999", res.RemainingTokenAmountIn.Amount.String())
}

// Directions that spend the same liquidity must shrink together, or a split route overfills.
func TestPoolSimulator_UpdateBalance(t *testing.T) {
	t.Parallel()
	s := newSim(t)
	cloned := s.CloneState()
	cloned.UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: "usdg", Amount: big.NewInt(1500000)},
		TokenAmountOut: pool.TokenAmount{Token: "usdc", Amount: big.NewInt(1500000)},
	})
	limits := func(p pool.IPoolSimulator, i, j int) uint64 { return p.(*PoolSimulator).Limits[i][j].Uint64() }
	assert.EqualValues(t, 1500000, limits(cloned, 1, 0)) // USDS->USDC: same output reserve
	assert.EqualValues(t, 1500000, limits(cloned, 2, 0))
	assert.EqualValues(t, 500000, limits(cloned, 2, 1))  // USDG->USDS: same DLRS side
	assert.EqualValues(t, 2000000, limits(cloned, 0, 1)) // untouched
	assert.EqualValues(t, 3000000, limits(s, 1, 0))
	assert.Equal(t, []string{"usdc", "usds"}, s.CanSwapFrom("usdg"))
}

func TestPoolSimulator_QueueGas(t *testing.T) {
	t.Parallel()
	s := newSim(t)
	s.Limits[0][1].SetUint64(1e10)
	s.Queues[1][0].SetUint64(1200e6) // at most 3 orders wait for USDS->USDC
	quote := func(amount int64) int64 {
		res, err := s.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: "usdc", Amount: big.NewInt(amount)}, TokenOut: "usds"})
		require.NoError(t, err)
		return res.Gas
	}
	assert.Equal(t, gasHubSwap+queuePositionGas, quote(1e6))
	assert.Equal(t, gasHubSwap+3*queuePositionGas, quote(2000e6))
}
