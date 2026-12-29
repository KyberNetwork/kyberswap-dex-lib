package eclp

import (
	"errors"
	"fmt"
	"math/big"
	"math/rand"
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/base"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// buildPool builds poolJSON as NewPoolSimulator does and returns its swapper too; without the invariant cache when
// cached is false, which computes the invariant for every quote, as before it.
func buildPool(t testing.TB, poolJSON string, cached bool) (*base.PoolSimulator, *PoolSimulator) {
	t.Helper()
	var e entity.Pool
	require.NoError(t, json.Unmarshal([]byte(poolJSON), &e))
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(e.Extra), &extra))
	if extra.Buffers == nil {
		extra.Buffers = make([]*shared.ExtraBuffer, len(e.Tokens))
	}
	var staticExtra shared.StaticExtra
	require.NoError(t, json.Unmarshal([]byte(e.StaticExtra), &staticExtra))
	sw := newSwapper(extra)
	if !cached {
		sw.inv = nil
	}
	sim, err := base.NewPoolSimulator(pool.FactoryParams{EntityPool: e}, extra.Extra, &staticExtra, sw, nil)
	require.NoError(t, err)
	return sim, sw
}

func frac(x *big.Int, num, den int64) *big.Int {
	return new(big.Int).Div(new(big.Int).Mul(x, big.NewInt(num)), big.NewInt(den))
}

// The invariant depends only on the balances, and OnSwap now takes it from the cache when it is given the balances
// the pool was built with. Through 30 random swaps, after which the pool's balances are no longer the cached ones,
// every quote in both directions, CalcAmountOut from dust to past the pool's bounds and CalcAmountIn, must match a
// copy of the pool without the cache: same amount, fee, gas and error.
func TestInvariantCacheMatchesUncachedThroughSwaps(t *testing.T) {
	for _, poolJSON := range []string{pool1JSON, pool2JSON} {
		sim, _ := buildPool(t, poolJSON, true)
		ref, _ := buildPool(t, poolJSON, false)
		tokens := sim.Info.Tokens
		rng := rand.New(rand.NewSource(1))

		for swap := range 30 {
			for in := range 2 {
				reserveIn, reserveOut := sim.Info.Reserves[in].ToBig(), sim.Info.Reserves[1-in].ToBig()
				for k, amount := range []*big.Int{big.NewInt(1000), frac(reserveIn, 1, 1e6), frac(reserveIn, 1, 1000),
					frac(reserveIn, 1, 100), frac(reserveIn, 1, 10), frac(reserveIn, 1, 2), frac(reserveIn, 2, 1)} {
					msg := fmt.Sprintf("%s swap %d, in %d, amount %d", sim.Info.Address, swap, in, k)
					params := testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: tokens[in], Amount: amount},
						TokenOut: tokens[1-in]}
					want, wantErr := testutil.QuoteOut(ref, params)
					got, gotErr := testutil.QuoteOut(sim, params)
					require.Equal(t, wantErr, gotErr, msg)
					if wantErr == nil {
						require.Zero(t, want.TokenAmountOut.Amount.Cmp(got.TokenAmountOut.Amount), msg)
						require.Zero(t, want.Fee.Amount.Cmp(got.Fee.Amount), msg)
						require.Equal(t, want.Gas, got.Gas, msg)
					}
				}
				for k, amountOut := range []*big.Int{frac(reserveOut, 1, 1000), frac(reserveOut, 1, 10)} {
					msg := fmt.Sprintf("%s swap %d, in %d, amount out %d", sim.Info.Address, swap, in, k)
					params := testutil.CalcAmountInParams{TokenAmountOut: pool.TokenAmount{Token: tokens[1-in],
						Amount: amountOut}, TokenIn: tokens[in]}
					want, wantErr := testutil.CalcAmountInNative(ref, params)
					got, gotErr := testutil.CalcAmountInNative(sim, params)
					require.Equal(t, wantErr, gotErr, msg)
					if wantErr == nil {
						require.Zero(t, want.TokenAmountIn.Amount.Cmp(got.TokenAmountIn.Amount), msg)
						require.Zero(t, want.Fee.Amount.Cmp(got.Fee.Amount), msg)
					}
				}
			}

			in := rng.Intn(2)
			amount := frac(sim.Info.Reserves[in].ToBig(), 1+rng.Int63n(50), 1000)
			params := testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: tokens[in], Amount: amount},
				TokenOut: tokens[1-in]}
			for _, s := range []*base.PoolSimulator{sim, ref} {
				res, err := testutil.QuoteOut(s, params)
				if err != nil {
					continue // past the pool's bounds: no swap, the same for both (checked above)
				}
				testutil.LegacySim{IPoolSim: s}.UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: params.TokenAmountIn,
					TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
			}
		}
	}
}

// A quote must take the invariant from the cache: a planted wrong invariant changes the quote, and a planted error
// is returned. Without this, a cache that is never used would pass every other test.
func TestInvariantCacheIsUsed(t *testing.T) {
	sim, sw := buildPool(t, pool1JSON, true)
	params := testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[0],
		Amount: big.NewInt(1e18)}, TokenOut: sim.Info.Tokens[1]}
	want, err := testutil.QuoteOut(sim, params)
	require.NoError(t, err)

	sw.inv.invariant = new(int256.Int).Mul(sw.inv.invariant, int256.NewInt(2))
	got, err := testutil.QuoteOut(sim, params)
	if err == nil {
		require.NotZero(t, want.TokenAmountOut.Amount.Cmp(got.TokenAmountOut.Amount))
	}

	planted := errors.New("planted")
	sw.inv.err = planted
	_, err = testutil.QuoteOut(sim, params)
	require.ErrorIs(t, err, planted)
}

// OnSwap uses the cache only for the balances it was found for: with either balance moved alone, by one wei or by 1%
// (which moves the invariant), it must give what a swapper without the cache gives.
func TestInvariantCacheOnlyForItsBalances(t *testing.T) {
	_, sw := buildPool(t, pool1JSON, true)
	_, ref := buildPool(t, pool1JSON, false)
	for i := range 2 {
		for _, move := range []func(*uint256.Int) *uint256.Int{
			func(b *uint256.Int) *uint256.Int { return new(uint256.Int).Add(b, uint256.NewInt(1)) },
			func(b *uint256.Int) *uint256.Int {
				return new(uint256.Int).Sub(b, new(uint256.Int).Div(b, uint256.NewInt(100)))
			},
		} {
			moved := []*uint256.Int{sw.inv.balances[0].Clone(), sw.inv.balances[1].Clone()}
			moved[i] = move(moved[i])
			param := shared.PoolSwapParams{Kind: shared.ExactIn, AmountGivenScaled18: uint256.NewInt(1e18),
				BalancesScaled18: moved, IndexIn: 0, IndexOut: 1}
			want, wantErr := ref.OnSwap(param)
			got, gotErr := sw.OnSwap(param)
			require.Equal(t, wantErr, gotErr, "balance %d moved to %s", i, moved[i])
			require.Equal(t, want, got, "balance %d moved to %s", i, moved[i])
		}
	}

	moved := []*uint256.Int{sw.inv.balances[0].Clone(), new(uint256.Int).Sub(&sw.inv.balances[1],
		new(uint256.Int).Div(&sw.inv.balances[1], uint256.NewInt(100)))}
	invariant, _, err := math.GyroECLPMath.CalculateInvariantWithError(moved, &sw.eclpParams.Params, &sw.eclpParams.D)
	require.NoError(t, err)
	require.False(t, invariant.Eq(sw.inv.invariant), "a 1% move must move the invariant, or this test proves nothing")
}

// Balances whose invariant can't be found (one doesn't fit an int256) fail every quote; the cache keeps the error
// and returns it as computing it would.
func TestInvariantCacheKeepsError(t *testing.T) {
	_, sw := buildPool(t, pool1JSON, true)
	_, ref := buildPool(t, pool1JSON, false)
	balances := []*uint256.Int{new(uint256.Int).Lsh(uint256.NewInt(1), 255), uint256.NewInt(1e18)}
	sw.inv = newInvariantAt(balances, sw.eclpParams)
	require.Error(t, sw.inv.err)

	param := shared.PoolSwapParams{Kind: shared.ExactIn, AmountGivenScaled18: uint256.NewInt(1e18),
		BalancesScaled18: balances, IndexIn: 0, IndexOut: 1}
	_, wantErr := ref.OnSwap(param)
	_, gotErr := sw.OnSwap(param)
	require.Error(t, wantErr)
	require.Equal(t, wantErr, gotErr)
}

// NewPoolSimulator's swapper holds the invariant of the pool's balances.
func TestNewSwapperFindsTheInvariant(t *testing.T) {
	var e entity.Pool
	require.NoError(t, json.Unmarshal([]byte(pool1JSON), &e))
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(e.Extra), &extra))
	sw := newSwapper(extra)
	require.NotNil(t, sw.inv)
	invariant, invErr, err := math.GyroECLPMath.CalculateInvariantWithError(extra.BalancesLiveScaled18,
		&extra.ECLPParams.Params, &extra.ECLPParams.D)
	require.NoError(t, err)
	require.NoError(t, sw.inv.err)
	require.True(t, invariant.Eq(sw.inv.invariant))
	require.True(t, invErr.Eq(sw.inv.invErr))
	require.True(t, extra.BalancesLiveScaled18[0].Eq(&sw.inv.balances[0]))
	require.True(t, extra.BalancesLiveScaled18[1].Eq(&sw.inv.balances[1]))
}

// Quotes run concurrently on one simulator and all read the cache.
func TestInvariantCacheConcurrentSafe(t *testing.T) {
	sim, _ := buildPool(t, pool1JSON, true)
	_, err := testutil.MustConcurrentSafe(t, func() (*testutil.CalcAmountOutResult, error) {
		return testutil.QuoteOut(sim, testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[0],
			Amount: big.NewInt(1e18)}, TokenOut: sim.Info.Tokens[1]})
	})
	require.NoError(t, err)
}

func BenchmarkCalcAmountOut(b *testing.B) {
	for _, bc := range []struct {
		name   string
		cached bool
	}{{"invariant per quote", false}, {"invariant cached", true}} {
		b.Run(bc.name, func(b *testing.B) {
			sim, _ := buildPool(b, pool1JSON, bc.cached)
			params := testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[0],
				Amount: big.NewInt(1e18)}, TokenOut: sim.Info.Tokens[1]}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := testutil.QuoteOut(sim, params); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
