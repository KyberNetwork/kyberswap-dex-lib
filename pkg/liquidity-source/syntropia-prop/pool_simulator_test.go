package syntropiaprop

import (
	"math/big"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	orderbook "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/order-book"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Pool.quote at the fixture's block, for sizes at and between the lens's levels. The
// simulator must never quote above the pool, and stays within 20 bps of it.
func TestPoolSimulator_CalcAmountOut_AgainstPoolQuote(t *testing.T) {
	t.Parallel()
	simulator := fixtureSimulator(t)
	for _, tc := range []struct{ tokenIn, tokenOut, amountIn, poolQuote string }{
		{testWETH, testUSDC, "1000000000000000", "1682602"},
		{testWETH, testUSDC, "500000000000000000", "841249514"},
		{testWETH, testUSDC, "1114009185377069829", "1874174999"},
		{testWETH, testUSDC, "3000000000000000000", "5045916651"},
		{testWETH, testUSDC, "10000000000000000000", "16804994962"},
		{testWETH, testUSDC, "30000000000000000000", "50309807346"},
		{testUSDC, testWETH, "1000000", "593959990731442"},
		{testUSDC, testWETH, "500000000", "296968706739309967"},
		{testUSDC, testWETH, "3000000000", "1781482493716988193"},
		{testUSDC, testWETH, "12000000000", "7121167362798628728"},
		{testUSDC, testWETH, "30000000000", "17779087522502985544"},
	} {
		result, err := testutil.QuoteOut(simulator, testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: bi(tc.amountIn)},
			TokenOut:      tc.tokenOut,
		})
		require.NoError(t, err, tc.amountIn)
		got, want := result.TokenAmountOut.Amount, bi(tc.poolQuote)
		require.LessOrEqual(t, got.Cmp(want), 0, "%s in: quoted %s above the pool's %s", tc.amountIn, got, want)
		floor := new(big.Int).Div(new(big.Int).Mul(want, big.NewInt(9_980)), big.NewInt(10_000))
		require.GreaterOrEqual(t, got.Cmp(floor), 0, "%s in: quoted %s, over 20 bps under the pool's %s", tc.amountIn, got, want)
		require.Equal(t, int64(defaultGas), result.Gas)
	}
}

// The pool reverts above its last level (36 WETH and 34,000 USDC both did at the fixture's
// block), so the simulator must refuse those sizes too.
func TestPoolSimulator_CalcAmountOut_AboveDepth(t *testing.T) {
	t.Parallel()
	simulator := fixtureSimulator(t)
	for _, tc := range []struct{ tokenIn, tokenOut, amountIn string }{
		{testWETH, testUSDC, "36000000000000000000"},
		{testUSDC, testWETH, "34000000000"},
	} {
		_, err := testutil.QuoteOut(simulator, testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: tc.tokenIn, Amount: bi(tc.amountIn)},
			TokenOut:      tc.tokenOut,
		})
		require.ErrorIs(t, err, orderbook.ErrInsufficientLiquidity)
	}
}

func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: fixtureSimulator(t)})
}

// A second swap must be priced after the first: two halves add up to one whole.
func TestPoolSimulator_UpdateBalance(t *testing.T) {
	t.Parallel()
	half, whole := bi("5000000000000000000"), bi("10000000000000000000")
	quote := func(s *PoolSimulator, amountIn *big.Int) *testutil.CalcAmountOutResult {
		result, err := testutil.QuoteOut(s, testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: testWETH, Amount: amountIn},
			TokenOut:      testUSDC,
		})
		require.NoError(t, err)
		return result
	}

	original := fixtureSimulator(t)
	split := original.CloneState().(*PoolSimulator)
	first := quote(split, half)
	testutil.LegacySim{IPoolSim: split}.UpdateBalance(testutil.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: testWETH, Amount: half},
		TokenAmountOut: *first.TokenAmountOut,
	})
	second := quote(split, half)
	require.Less(t, second.TokenAmountOut.Amount.Cmp(first.TokenAmountOut.Amount), 0)

	sum := new(big.Int).Add(first.TokenAmountOut.Amount, second.TokenAmountOut.Amount)
	diff := new(big.Int).Sub(sum, quote(original, whole).TokenAmountOut.Amount)
	require.LessOrEqual(t, diff.CmpAbs(big.NewInt(2)), 0)
	require.Equal(t, first.TokenAmountOut.Amount, quote(original, half).TokenAmountOut.Amount,
		"a clone's swap must not move the original")
}

// Route finding refuses a snapshot older than maxAge; the liquidity indexer never does.
func TestPoolSimulator_StaleCheck(t *testing.T) {
	t.Parallel()
	old := fixturePool(t, maxAge+5*time.Second, time.Minute)
	_, err := NewPoolSimulator(pool.FactoryParams{EntityPool: old, Opts: pool.FactoryOpts{StaleCheck: true}})
	require.ErrorIs(t, err, orderbook.ErrLevelsTooOld)
	_, err = NewPoolSimulator(pool.FactoryParams{EntityPool: old})
	require.NoError(t, err)
}

func TestPoolSimulator_MetaInfoAndLimit(t *testing.T) {
	t.Parallel()
	simulator := fixtureSimulator(t)
	require.Equal(t, pool.MetaInfo{ApprovalAddress: testPool, BlockNumber: 62603623},
		simulator.GetMetaInfo(testWETH, testUSDC))
	require.Equal(t, map[string]*big.Int{testWETH: fixtureBalanceWETH.ToBig(), testUSDC: fixtureBalanceUSDC.ToBig()},
		testutil.LegacySim{IPoolSim: simulator}.CalculateLimit())
}

func TestPoolSimulator_ZeroAmountOut(t *testing.T) {
	t.Parallel()
	_, err := testutil.QuoteOut(fixtureSimulator(t), testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testWETH, Amount: big.NewInt(1)},
		TokenOut:      testUSDC,
	})
	require.ErrorIs(t, err, ErrZeroAmountOut)
}

// The pool reverts past the price's expiry, so a price is refused expiryMargin early, at the
// wall clock when routing and at the snapshot's time when indexing.
func TestPoolSimulator_Expiry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		age, expiresIn time.Duration
		staleCheck     bool
		want           error
	}{
		{0, 10 * time.Second, true, nil},
		{0, time.Second, true, ErrPriceExpired},
		{0, -time.Second, true, ErrPriceExpired},
		{time.Minute, 10 * time.Second, false, nil},
		{time.Minute, time.Second, false, ErrPriceExpired},
	} {
		simulator, err := NewPoolSimulator(pool.FactoryParams{
			EntityPool: fixturePool(t, tc.age, tc.expiresIn),
			Opts:       pool.FactoryOpts{StaleCheck: tc.staleCheck},
		})
		require.NoError(t, err)
		_, err = testutil.QuoteOut(simulator, testutil.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: testWETH, Amount: bi("1000000000000000000")},
			TokenOut:      testUSDC,
		})
		require.ErrorIs(t, err, tc.want, "%+v", tc)
		_, err = testutil.CalcAmountInNative(simulator, testutil.CalcAmountInParams{
			TokenAmountOut: pool.TokenAmount{Token: testUSDC, Amount: big.NewInt(1_000_000)},
			TokenIn:        testWETH,
		})
		require.ErrorIs(t, err, tc.want, "%+v", tc)
	}
}

// decaySimulator is the fixture pool with the pool's rules in its extra, quoted `remaining`
// before its price expires.
func decaySimulator(t *testing.T, remaining time.Duration, decayMax uint16, window uint8) *PoolSimulator {
	t.Helper()
	p := fixturePool(t, 0, remaining)
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	extra.DecayMax, extra.DecayWindow = decayMax, window
	b, err := json.Marshal(extra)
	require.NoError(t, err)
	p.Extra = string(b)
	s, err := NewPoolSimulator(pool.FactoryParams{EntityPool: p})
	require.NoError(t, err)
	return s
}

func calcOut(t *testing.T, s *PoolSimulator, in string) *big.Int {
	t.Helper()
	r, err := testutil.QuoteOut(s, testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: testWETH, Amount: bi(in)},
		TokenOut:      testUSDC,
	})
	require.NoError(t, err)
	return r.TokenAmountOut.Amount
}

// The decay fee ramps from 0 to decayMax over the window before expiry, read where the swap
// lands (expiryMargin after the quote). Without it the quote exceeds what the pool pays.
func TestPoolSimulator_Decay(t *testing.T) {
	t.Parallel()
	const in = "10000000000000000000"
	full := calcOut(t, fixtureSimulator(t), in)
	for _, tc := range []struct {
		remaining time.Duration
		pips      int64 // expected decay in ppm of the undecayed output
	}{
		{30 * time.Second, 0}, // before the window
		{12 * time.Second, 0}, // lands at the window's start
		{11 * time.Second, 100},
		{9 * time.Second, 300},
		{7 * time.Second, 500},
		{4 * time.Second, 800},
		{3 * time.Second, 900},
	} {
		got := calcOut(t, decaySimulator(t, tc.remaining, 1000, 10), in)
		want := new(big.Int).Div(new(big.Int).Mul(full, big.NewInt(1_000_000-tc.pips)), big.NewInt(1_000_000))
		require.Equal(t, want.String(), got.String(), "remaining %s", tc.remaining)
	}
	// A pool stored without the fields, or with zero rules, quotes no decay.
	require.Equal(t, full, calcOut(t, decaySimulator(t, 3*time.Second, 0, 10), in))
	require.Equal(t, full, calcOut(t, decaySimulator(t, 3*time.Second, 1000, 0), in))
}

// CalcAmountIn must ask for enough input that the decayed output covers the request.
func TestPoolSimulator_DecayCalcAmountIn(t *testing.T) {
	t.Parallel()
	s := decaySimulator(t, 3*time.Second, 1000, 10)
	want := big.NewInt(5_000_000_000)
	in, err := testutil.CalcAmountInNative(s, testutil.CalcAmountInParams{
		TokenAmountOut: pool.TokenAmount{Token: testUSDC, Amount: want},
		TokenIn:        testWETH,
	})
	require.NoError(t, err)
	out, err := testutil.QuoteOut(s, testutil.CalcAmountOutParams{TokenAmountIn: *in.TokenAmountIn, TokenOut: testUSDC})
	require.NoError(t, err)
	require.GreaterOrEqual(t, out.TokenAmountOut.Amount.Cmp(want), 0)
	slack := new(big.Int).Div(want, big.NewInt(100_000)) // within 0.001%
	require.LessOrEqual(t, new(big.Int).Sub(out.TokenAmountOut.Amount, want).Cmp(slack), 0)
}
