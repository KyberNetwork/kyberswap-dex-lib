package dpp

import (
	"bytes"
	"fmt"
	"math/big"
	"sync"
	"testing"

	"github.com/KyberNetwork/msgpack/v5"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/libv2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/dodo/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// adjustedCacheFixtures are pool states copied from pool_simulator_test.go, covering the R states the package sees.
var adjustedCacheFixtures = []string{
	"{\"address\":\"0x8f11519f4f7c498e1f940b9de187d9c390321016\",\"swapFee\":3000000000000000,\"exchange\":\"dodo-dpp\",\"type\":\"dodo-dpp\",\"timestamp\":1716868655,\"reserves\":[\"5682349893627314\",\"18472539\"],\"tokens\":[{\"address\":\"0x82af49447d8a07e3bd95bd0d56f35241523fbab1\",\"name\":\"Wrapped Ether\",\"symbol\":\"WETH\",\"decimals\":18,\"weight\":50,\"swappable\":true},{\"address\":\"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9\",\"name\":\"Tether USD\",\"symbol\":\"USDT\",\"decimals\":6,\"weight\":50,\"swappable\":true}],\"extra\":\"{\\\"i\\\":\\\"1200000000\\\",\\\"K\\\":\\\"1000000000000000000\\\",\\\"B\\\":\\\"5682349893627314\\\",\\\"Q\\\":\\\"18472539\\\",\\\"B0\\\":\\\"10116304445839343\\\",\\\"Q0\\\":\\\"9000000\\\",\\\"R\\\":\\\"1\\\",\\\"mtFeeRate\\\":\\\"0\\\",\\\"lpFeeRate\\\":\\\"3000000000000000\\\",\\\"swappable\\\":true}\",\"staticExtra\":\"{\\\"poolId\\\":\\\"0x8f11519f4f7c498e1f940b9de187d9c390321016\\\",\\\"lpToken\\\":\\\"\\\",\\\"type\\\":\\\"DPP\\\",\\\"tokens\\\":[\\\"0x82af49447d8a07e3bd95bd0d56f35241523fbab1\\\",\\\"0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9\\\"],\\\"dodoV1SellHelper\\\":\\\"0xa5f36e822540efd11fcd77ec46626b916b217c3e\\\"}\"}",
	"{\"address\":\"0xb7392c0d85676de049121771c1edb31edd446336\",\"swapFee\":500000000000000,\"exchange\":\"dodo-dpp\",\"type\":\"dodo-dpp\",\"timestamp\":1716868655,\"reserves\":[\"900000000000000000\",\"100000\"],\"tokens\":[{\"address\":\"0xfea7a6a0b346362bf88a9e4a88416b77a57d6c2a\",\"name\":\"Magic Internet Money\",\"symbol\":\"MIM\",\"decimals\":18,\"weight\":50,\"swappable\":true},{\"address\":\"0xaf88d065e77c8cc2239327c5edb3a432268e5831\",\"name\":\"USD Coin\",\"symbol\":\"USDC\",\"decimals\":6,\"weight\":50,\"swappable\":true}],\"extra\":\"{\\\"i\\\":\\\"1000000\\\",\\\"K\\\":\\\"250000000000000\\\",\\\"B\\\":\\\"900000000000000000\\\",\\\"Q\\\":\\\"100000\\\",\\\"B0\\\":\\\"900000000000000000\\\",\\\"Q0\\\":\\\"100000\\\",\\\"R\\\":\\\"0\\\",\\\"mtFeeRate\\\":\\\"0\\\",\\\"lpFeeRate\\\":\\\"500000000000000\\\",\\\"swappable\\\":true}\",\"staticExtra\":\"{\\\"poolId\\\":\\\"0xb7392c0d85676de049121771c1edb31edd446336\\\",\\\"lpToken\\\":\\\"\\\",\\\"type\\\":\\\"DPP\\\",\\\"tokens\\\":[\\\"0xfea7a6a0b346362bf88a9e4a88416b77a57d6c2a\\\",\\\"0xaf88d065e77c8cc2239327c5edb3a432268e5831\\\"],\\\"dodoV1SellHelper\\\":\\\"0xa5f36e822540efd11fcd77ec46626b916b217c3e\\\"}\"}",
	"{\"address\":\"0xa7548448f4c774e3c3005bcfe81cd21b5925e91a\",\"swapFee\":673452870000000,\"exchange\":\"dodo-dpp\",\"type\":\"dodo-dpp\",\"timestamp\":1783052459,\"reserves\":[\"271642564\",\"107968931941\"],\"tokens\":[{\"address\":\"0x152b9d0fdc40c096757f570a51e494bd4b943e50\",\"symbol\":\"BTC.b\",\"decimals\":8,\"swappable\":true},{\"address\":\"0xb97ef9ef8734c71904d8002f8b6bc66dd9c48a6e\",\"symbol\":\"USDC\",\"decimals\":6,\"swappable\":true}],\"extra\":\"{\\\"i\\\":\\\"613303610000000000000\\\",\\\"K\\\":\\\"1000000000000000\\\",\\\"B\\\":\\\"271642564\\\",\\\"Q\\\":\\\"107968931941\\\",\\\"B0\\\":\\\"222879308\\\",\\\"Q0\\\":\\\"137867333514\\\",\\\"R\\\":\\\"2\\\",\\\"mtFeeRate\\\":\\\"0\\\",\\\"lpFeeRate\\\":\\\"673452870000000\\\",\\\"mB\\\":\\\"1000\\\",\\\"mQ\\\":\\\"1000000\\\"}\",\"staticExtra\":\"{\\\"poolId\\\":\\\"0xa7548448f4c774e3c3005bcfe81cd21b5925e91a\\\",\\\"type\\\":\\\"DPP\\\",\\\"dodoV1SellHelper\\\":\\\"0xf7c5311b618e6dfbbc34210c92d2c9675d7eddca\\\"}\"}",
}

func newAdjustedCacheSims(tb testing.TB) []*PoolSimulator {
	tb.Helper()
	sims := make([]*PoolSimulator, 0, len(adjustedCacheFixtures))
	for _, s := range adjustedCacheFixtures {
		var ep entity.Pool
		require.NoError(tb, json.Unmarshal([]byte(s), &ep))
		sim, err := NewPoolSimulator(ep)
		require.NoError(tb, err)
		sims = append(sims, sim)
	}
	return sims
}

// benchAmountIn is 0.1% of the tokenIn reserve (or 1e15 for an empty reserve): a typical split size.
func benchAmountIn(sim *PoolSimulator, in int) *big.Int {
	r := sim.Info.Reserves[in].ToBig()
	if r.Sign() == 0 {
		return big.NewInt(1e15)
	}
	return new(big.Int).Add(new(big.Int).Div(r, big.NewInt(1000)), big.NewInt(1))
}

func BenchmarkCalcAmountOut(b *testing.B) {
	for _, sim := range newAdjustedCacheSims(b) {
		for in := range 2 {
			params := testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[in], Amount: benchAmountIn(sim, in)},
				TokenOut:      sim.Info.Tokens[1-in],
			}
			b.Run(fmt.Sprintf("%s/R%d/in%d", sim.Info.Address[:10], sim.R, in), func(b *testing.B) {
				for b.Loop() {
					_, _ = sim.CalcAmountOut(params)
				}
			})
		}
	}
}

// quoteUncached quotes sim the way CalcAmountOut did before the cache: adjusting the target for this quote.
func quoteUncached(sim *PoolSimulator, params testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	uncached := *sim
	uncached.adjusted = nil
	return uncached.CalcAmountOut(params)
}

func requireSameQuote(t *testing.T, want, got *testutil.CalcAmountOutResult, wantErr, gotErr error, msg string) {
	t.Helper()
	require.Equal(t, fmt.Sprint(wantErr), fmt.Sprint(gotErr), msg)
	if wantErr != nil {
		return
	}
	require.Equal(t, want.TokenAmountOut.Amount.String(), got.TokenAmountOut.Amount.String(), msg)
	require.Equal(t, want.Gas, got.Gas, msg)
}

func fraction(r *big.Int, den int64) *big.Int {
	if r.Sign() == 0 {
		return big.NewInt(1e15)
	}
	return new(big.Int).Add(new(big.Int).Div(r, big.NewInt(den)), big.NewInt(1))
}

// TestAdjustedCache_MatchesUncached walks each fixture through a chain of swaps (small and large, both ways, and
// ones that pay past the adjusted target, which moves R in dpp) and checks every quote against the per-quote
// adjustment (quotes that fail included; a state whose adjustment fails is TestAdjustedCache_FailedAdjustment). It
// fails if a state write does not refresh the cache.
func TestAdjustedCache_MatchesUncached(t *testing.T) {
	t.Parallel()
	totalSwaps := 0
	defer func() { require.Positive(t, totalSwaps, "the chains applied no swap") }()
	for _, sim := range newAdjustedCacheSims(t) {
		t.Run(sim.Info.Address, func(t *testing.T) {
			require.NotNil(t, sim.adjusted, "NewPoolSimulator caches the adjusted state")
			seenR := map[int]bool{int(sim.R): true}
			swaps := 0
			for step := range 8 {
				for in := range 2 {
					for _, den := range []int64{1000, 10, 2} {
						params := testutil.CalcAmountOutParams{
							TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[in], Amount: fraction(sim.Info.Reserves[in].ToBig(), den)},
							TokenOut:      sim.Info.Tokens[1-in],
						}
						want, wantErr := quoteUncached(sim, params)
						got, gotErr := sim.CalcAmountOut(params)
						requireSameQuote(t, want, got, wantErr, gotErr, fmt.Sprintf("step %d in %d den %d", step, in, den))
					}
				}

				// Apply one successful swap: alternate direction, every third step a large one, and every fourth
				// step one that pays past the target so R crosses (in dpp and dsp, which track R).
				den := int64(20)
				if step%3 == 2 {
					den = 2
				}
				applied := false
				for try, in := range []int{step % 2, 1 - step%2} {
					amount := fraction(sim.Info.Reserves[in].ToBig(), den)
					if step%4 == 3 && try == 0 {
						if crossIn, crossAmount, ok := crossTargetAmount(sim); ok {
							in, amount = crossIn, crossAmount
						}
					}
					params := testutil.CalcAmountOutParams{
						TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[in], Amount: amount},
						TokenOut:      sim.Info.Tokens[1-in],
					}
					res, err := sim.CalcAmountOut(params)
					if err != nil {
						t.Logf("step %d: no swap of %s in %d: %v", step, params.TokenAmountIn.Amount, in, err)
						continue
					}
					sim.UpdateBalance(testutil.UpdateBalanceParams{
						TokenAmountIn:  params.TokenAmountIn,
						TokenAmountOut: *res.TokenAmountOut,
						SwapInfo:       res.SwapInfo,
					})
					seenR[int(sim.R)] = true
					applied = true
					break
				}
				if !applied {
					break
				}
				swaps++
			}
			totalSwaps += swaps
			t.Logf("swaps applied: %d, R states seen: %v", swaps, seenR)
		})
	}
}

func TestAdjustedCache_CloneState(t *testing.T) {
	t.Parallel()
	for _, sim := range newAdjustedCacheSims(t) {
		for in := range 2 {
			params := testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[in], Amount: fraction(sim.Info.Reserves[in].ToBig(), 20)},
				TokenOut:      sim.Info.Tokens[1-in],
			}
			if _, err := sim.CalcAmountOut(params); err != nil {
				continue
			}
			testutil.TestCloneState(t, testutil.LegacySim{IPoolSim: sim}, params, nil)
		}
	}
}

// TestAdjustedCache_ConcurrentQuotes shares one simulator (and its cached state) between goroutines, as the router
// does; run with -race.
func TestAdjustedCache_ConcurrentQuotes(t *testing.T) {
	t.Parallel()
	for _, sim := range newAdjustedCacheSims(t) {
		type quote struct {
			res *testutil.CalcAmountOutResult
			err error
		}
		var (
			wg     sync.WaitGroup
			params [2]testutil.CalcAmountOutParams
			got    [8][50]quote
		)
		for in := range 2 {
			params[in] = testutil.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[in], Amount: fraction(sim.Info.Reserves[in].ToBig(), 100)},
				TokenOut:      sim.Info.Tokens[1-in],
			}
		}
		for g := range got {
			wg.Go(func() {
				for i := range got[g] {
					got[g][i].res, got[g][i].err = sim.CalcAmountOut(params[g%2])
				}
			})
		}
		wg.Wait()
		for g := range got { // compared here: require must not run in the goroutines
			want, wantErr := quoteUncached(sim, params[g%2])
			for _, q := range got[g] {
				requireSameQuote(t, want, q.res, wantErr, q.err, sim.Info.Address)
			}
		}
	}
}

// crossTargetAmount returns a sell that pays past the target: base when R is above one, quote when below. ok is
// false when there is no such sell (R is one, or the state has no adjusted target).
func crossTargetAmount(sim *PoolSimulator) (in int, amount *big.Int, ok bool) {
	adj := sim.adjusted
	if adj == nil || sim.R == libv2.RStateOne {
		return 0, nil, false
	}
	if sim.R == libv2.RStateBelowOne {
		in, amount = 1, new(big.Int).Sub(adj.Q0.ToBig(), adj.Q.ToBig())
	} else {
		in, amount = 0, new(big.Int).Sub(adj.B0.ToBig(), adj.B.ToBig())
	}
	if amount.Sign() <= 0 {
		return 0, nil, false
	}
	return in, amount.Add(amount, fraction(sim.Info.Reserves[in].ToBig(), 10)), true
}

// TestAdjustedCache_FailedAdjustment: a state whose adjustment fails (its safe math panics) is not cached, and its
// quotes fail with the same error as the per-quote adjustment.
func TestAdjustedCache_FailedAdjustment(t *testing.T) {
	t.Parallel()
	for _, sim := range newAdjustedCacheSims(t) {
		for _, r := range []libv2.RState{libv2.RStateBelowOne, libv2.RStateAboveOne} {
			bad := *sim
			bad.R = r
			// AdjustedTarget subtracts B0 from B (below one) or Q0 from Q (above one): make that underflow.
			bad.B0 = new(uint256.Int).AddUint64(bad.B, 1)
			bad.Q0 = new(uint256.Int).AddUint64(bad.Q, 1)
			bad.refreshAdjusted()
			require.Nil(t, bad.adjusted)
			for in := range 2 {
				params := testutil.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: bad.Info.Tokens[in], Amount: fraction(bad.Info.Reserves[in].ToBig(), 100)},
					TokenOut:      bad.Info.Tokens[1-in],
				}
				got, gotErr := bad.CalcAmountOut(params)
				require.Error(t, gotErr)
				want, wantErr := quoteUncached(&bad, params)
				requireSameQuote(t, want, got, wantErr, gotErr, fmt.Sprintf("R %d in %d", r, in))
			}
		}
	}
}

// msgpackRoundTrip encodes and decodes sim with the settings of pkg/msgpack (which imports this package, so the test
// cannot use it): structs as positional arrays, unexported fields included.
func msgpackRoundTrip(t *testing.T, sim *PoolSimulator) ([]byte, *PoolSimulator) {
	t.Helper()
	var buf bytes.Buffer
	en := msgpack.NewEncoder(&buf)
	en.IncludeUnexported(true)
	en.SetForceAsArray(true)
	require.NoError(t, en.Encode(sim))
	encoded := bytes.Clone(buf.Bytes())

	de := msgpack.NewDecoder(bytes.NewReader(encoded))
	de.IncludeUnexported(true)
	de.SetForceAsArray(true)
	var decoded PoolSimulator
	require.NoError(t, de.Decode(&decoded))
	return encoded, &decoded
}

// TestAdjustedCache_Msgpack: a decoded simulator keeps the cache and the unsynced balances, and quotes the same.
func TestAdjustedCache_Msgpack(t *testing.T) {
	t.Parallel()
	for _, sim := range newAdjustedCacheSims(t) {
		for _, unsynced := range []shared.V2Unsynced{{}, unsyncedOf(sim)} {
			sim := sim.CloneState().(*PoolSimulator)
			sim.unsynced = unsynced
			_, decoded := msgpackRoundTrip(t, sim)
			require.Equal(t, sim.unsynced, decoded.unsynced)
			require.NotNil(t, decoded.adjusted)
			require.Equal(t, *sim.adjusted, *decoded.adjusted)
			for in := range 2 {
				params := testutil.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[in], Amount: fraction(sim.Info.Reserves[in].ToBig(), 50)},
					TokenOut:      sim.Info.Tokens[1-in],
				}
				want, wantErr := sim.CalcAmountOut(params)
				got, gotErr := decoded.CalcAmountOut(params)
				requireSameQuote(t, want, got, wantErr, gotErr, fmt.Sprintf("%s in %d", sim.Info.Address, in))
			}
		}
	}
}

// unsyncedOf is a surplus of base and a deficit of quote of a thousandth of the reserves.
func unsyncedOf(sim *PoolSimulator) shared.V2Unsynced {
	var u shared.V2Unsynced
	u.Surplus[0].SetFromBig(fraction(sim.Info.Reserves[0].ToBig(), 1000))
	u.Deficit[1].SetFromBig(fraction(sim.Info.Reserves[1].ToBig(), 1000))
	return u
}
