package redemption

import (
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// testSimEntity is mainnet block 26743887 as the tracker read it. ETH out is closed there: the
// LiquidityPool holds 188 ETH, below the watermark.
func testSimEntity(t *testing.T) entity.Pool {
	t.Helper()
	data, err := os.ReadFile("testdata/pool.json")
	require.NoError(t, err)
	var p entity.Pool
	require.NoError(t, json.Unmarshal(data, &p))
	return p
}

func testSim(t *testing.T) *PoolSimulator {
	t.Helper()
	sim, err := NewPoolSimulator(pool.FactoryParams{EntityPool: testSimEntity(t)})
	require.NoError(t, err)
	return sim
}

// openETH lifts the watermark so ETH out quotes.
func openETH(t *testing.T) *PoolSimulator {
	sim := testSim(t)
	sim.Outputs[outETH].WatermarkBps = 0
	return sim
}

func quote(sim *PoolSimulator, in, out int, amount string) (*pool.CalcAmtOutResult, error) {
	return sim.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: sim.Info.Tokens[in], Amount: *uint256.MustFromDecimal(amount)},
		TokenOut:      sim.Info.Tokens[out],
	})
}

func TestPoolSimulator_CalcAmtOut(t *testing.T) {
	t.Parallel()
	sim := testSim(t)
	// quoteEtherFiRedemption of the deployed executor helper at the fixture's block
	for _, c := range []struct {
		in            int
		amount, stETH string
	}{
		{idxEETH, "1000000000000000000", "998999999999999998"},
		{idxEETH, "12345678901234567890", "12333333222333333320"},
		{idxEETH, "5000000000000000000000", "4994999999999999999997"},
		{idxWeETH, "1000000000000000000", "1110642762176474660"},
		{idxWeETH, "12345678901234567890", "13711638915810985210"},
		{idxWeETH, "5000000000000000000000", "5553213810882373314089"},
	} {
		res, err := quote(sim, c.in, idxStETH, c.amount)
		require.NoError(t, err)
		assert.Equal(t, c.stETH, res.TokenAmountOut.Amount.Dec(), "%d %s", c.in, c.amount)
		_, err = quote(sim, c.in, idxWETH, c.amount)
		assert.ErrorIs(t, err, ErrExceededRedeemable)
	}
}

func TestPoolSimulator_Refusals(t *testing.T) {
	t.Parallel()
	const one = "1000000000000000000"
	for _, c := range []struct {
		name    string
		in, out int
		amount  string
		set     func(*PoolSimulator)
		want    error
	}{
		{"reverse", idxStETH, idxEETH, one, nil, ErrUnsupportedSwap},
		{"eeth to weeth", idxEETH, idxWeETH, one, nil, ErrUnsupportedSwap},
		{"zero", idxEETH, idxStETH, "0", nil, ErrZeroAmount},
		{"over bucket", idxEETH, idxStETH, "18771000000000000000000", nil, ErrExceededRedeemable},
		{"burn limit", idxEETH, idxStETH, one, func(s *PoolSimulator) { s.BurnLimit = 1e8 }, ErrBurnRateLimit},
		{"manager paused", idxEETH, idxStETH, one, func(s *PoolSimulator) { s.Paused = true }, ErrPaused},
		{"paused until", idxEETH, idxStETH, one, func(s *PoolSimulator) { s.PausedUntil = 1 << 62 }, ErrPaused},
		{"restaker paused", idxEETH, idxStETH, one, func(s *PoolSimulator) { s.StETHPaused = true }, ErrPaused},
		{"weeth paused", idxWeETH, idxStETH, one, func(s *PoolSimulator) { s.WeETHPaused = true }, ErrPaused},
		{"lp paused", idxEETH, idxWETH, one, func(s *PoolSimulator) {
			s.Outputs[outETH].WatermarkBps, s.LPPaused = 0, true
		}, ErrPaused},
		{"price above peg", idxEETH, idxStETH, one, func(s *PoolSimulator) {
			s.PriceAnswer.SetUint64(1.02e18)
		}, ErrInvalidStETHPrice},
		{"price not positive", idxEETH, idxStETH, one, func(s *PoolSimulator) {
			s.PriceAnswer.Clear()
		}, ErrInvalidStETHPrice},
		{"price stale", idxEETH, idxStETH, one, func(s *PoolSimulator) {
			s.PriceUpdatedAt, s.StaleCheck = 1, true
		}, ErrStaleStETHPrice},
	} {
		sim := testSim(t)
		if c.set != nil {
			c.set(sim)
		}
		_, err := quote(sim, c.in, c.out, c.amount)
		assert.ErrorIs(t, err, c.want, c.name)
	}

	// without StaleCheck the age of the price is ignored
	sim := testSim(t)
	sim.PriceUpdatedAt = 1
	_, err := quote(sim, idxEETH, idxStETH, one)
	assert.NoError(t, err)
}

func TestPoolSimulator_UpdateState(t *testing.T) {
	t.Parallel()
	sim := openETH(t)
	clone := sim.CloneState()
	const amount = "100000000000000000000"
	before := sim.GetReserves()
	res, err := quote(sim, idxWeETH, idxWETH, amount)
	require.NoError(t, err)
	sim.UpdateState(pool.UpdateStateParams{SwapInfo: res.SwapInfo})

	// the ETH leaves the pool and draws down the ETH bucket, so less is redeemable
	assert.True(t, sim.GetReserves()[idxWETH].Lt(&before[idxWETH]))
	var left uint256.Int
	assert.Equal(t, sim.TotalValueInLp, *left.Sub(&clone.(*PoolSimulator).TotalValueInLp, &res.TokenAmountOut.Amount))
	assert.Less(t, sim.BurnLimit, clone.(*PoolSimulator).BurnLimit)
	assert.Equal(t, openETH(t).Extra, clone.(*PoolSimulator).Extra, "clone changed")

	// the rest of the liquidity (188 ETH) is now less than a second sale of the same size
	_, err = quote(sim, idxWeETH, idxWETH, amount)
	assert.ErrorIs(t, err, ErrExceededRedeemable)
}

func TestPoolSimulator_CalcAmtIn(t *testing.T) {
	t.Parallel()
	sim := openETH(t)
	for _, in := range []int{idxEETH, idxWeETH} {
		for _, out := range []int{idxStETH, idxWETH} {
			for _, want := range []string{"1000", "1000000007", "1000000000000000000", "150000000000000000000"} {
				res, err := sim.CalcAmtIn(pool.CalcAmtInParams{TokenIn: sim.Info.Tokens[in],
					TokenAmountOut: pool.TokenAmt{Token: sim.Info.Tokens[out], Amount: *uint256.MustFromDecimal(want)}})
				require.NoError(t, err)
				require.Nil(t, res.RemainingTokenAmountOut)
				got, err := quote(sim, in, out, res.TokenAmountIn.Amount.Dec())
				require.NoError(t, err)
				assert.False(t, got.TokenAmountOut.Amount.Lt(uint256.MustFromDecimal(want)), "%d %d %s", in, out, want)
				var less uint256.Int
				less.SubUint64(&res.TokenAmountIn.Amount, 1)
				if prev, err := quote(sim, in, out, less.Dec()); err == nil {
					assert.True(t, prev.TokenAmountOut.Amount.Lt(uint256.MustFromDecimal(want)), "not minimal")
				}
			}
			// more than the liquidity: the largest sale, and the rest as remaining
			want := uint256.MustFromDecimal("100000000000000000000000")
			res, err := sim.CalcAmtIn(pool.CalcAmtInParams{TokenIn: sim.Info.Tokens[in],
				TokenAmountOut: pool.TokenAmt{Token: sim.Info.Tokens[out], Amount: *want}})
			require.NoError(t, err)
			require.NotNil(t, res.RemainingTokenAmountOut)
			got, err := quote(sim, in, out, res.TokenAmountIn.Amount.Dec())
			require.NoError(t, err)
			var sum uint256.Int
			assert.Equal(t, *want, *sum.Add(&got.TokenAmountOut.Amount, &res.RemainingTokenAmountOut.Amount))
		}
	}

	// the eETH burn bucket binds below the manager's limit
	sim.BurnLimit = 50e9
	res, err := sim.CalcAmtIn(pool.CalcAmtInParams{TokenIn: sim.Info.Tokens[idxEETH], TokenAmountOut: pool.TokenAmt{
		Token: sim.Info.Tokens[idxStETH], Amount: *uint256.MustFromDecimal("100000000000000000000")}})
	require.NoError(t, err)
	require.NotNil(t, res.RemainingTokenAmountOut)
}

// The WETH output is paid in native ETH, which consumers must know to wrap it.
func TestPoolSimulator_NativeSwap(t *testing.T) {
	t.Parallel()
	sim := testSim(t)
	tokens, chain := sim.Info.Tokens, valueobject.ChainIDEthereum
	assert.True(t, sim.SwapReturnNativeOut(tokens[idxEETH], tokens[idxWETH], chain))
	assert.False(t, sim.SwapReturnNativeOut(tokens[idxEETH], tokens[idxStETH], chain))
	assert.False(t, sim.SwapReceiveNativeIn(tokens[idxEETH], tokens[idxWETH], chain))
}
