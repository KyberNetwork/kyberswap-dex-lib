package unipoolv3

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// chainCase is a pair's state, the live one at a block or one real calls reach on a fork of the chain, and what the
// deployed pair did with the swaps of some transactions on it.
type chainCase struct {
	Name string
	Pool entity.Pool
	Txs  []struct {
		Time  uint64 // block timestamp
		Swaps []struct {
			Token0Out bool
			AmountIn  string
			AmountOut string            // empty when the pair reverts
			Revert    string            // the pair's error
			State     map[string]string // the state's values the swap changed, by path
			Gas       int64             // what a route paid for the swap, its executor's hop included; 0 when not measured
		}
	}
}

func (c *chainCase) simulator(t testing.TB) *PoolSimulator {
	sim, err := NewPoolSimulator(tracked(t, c.Pool))
	require.NoError(t, err)
	sim.quoteAt = sim.state.ReadAt.Timestamp
	return sim
}

// tracked is p as the tracker of testConfig leaves it: the state read, and the config's gas skew of its tokens.
func tracked(t testing.TB, p entity.Pool) entity.Pool {
	var extra Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	extra.TokenGasSkew = testConfig().pairGasSkew(p.Tokens)
	raw, err := json.Marshal(extra)
	require.NoError(t, err)
	p.Extra = string(raw)
	return p
}

func chainCases(t testing.TB) []*chainCase { return casesIn(t, "testdata/swaps.jsonl") }

func casesIn(t testing.TB, file string) (cases []*chainCase) {
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	for dec := json.NewDecoder(bytes.NewReader(raw)); ; {
		var c chainCase
		err := dec.Decode(&c)
		if err == io.EOF {
			return cases
		}
		require.NoError(t, err)
		cases = append(cases, &c)
	}
}

func amountOutParams(sim *PoolSimulator, token0Out bool, amountIn string) pool.CalcAmountOutParams {
	in, out := sim.Info.Tokens[0], sim.Info.Tokens[1]
	if token0Out {
		in, out = out, in
	}
	amount, _ := new(big.Int).SetString(amountIn, 10)
	return pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: in, Amount: amount}, TokenOut: out}
}

// Each swap returns the deployed pair's output, or its revert, and UpdateBalance leaves the state the pair left: the
// next swap of the transaction starts from it.
func TestPoolSimulator_MatchesTheDeployedPair(t *testing.T) {
	t.Parallel()
	for _, c := range chainCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			orig := c.simulator(t)
			start := stateValues(t, orig)
			for i, tx := range c.Txs {
				sim := orig.CloneState().(*PoolSimulator)
				sim.quoteAt = tx.Time
				want := stateValues(t, sim)
				for j, swap := range tx.Swaps {
					at := fmt.Sprintf("transaction %d swap %d", i, j)
					params := amountOutParams(sim, swap.Token0Out, swap.AmountIn)
					hintChangesNothing(t, sim, swap.Token0Out, swap.AmountIn, at)
					res, err := sim.CalcAmountOut(params)
					if swap.Revert != "" {
						require.EqualError(t, err, swap.Revert, at)
						continue
					}
					require.NoError(t, err, at)
					require.Equal(t, swap.AmountOut, res.TokenAmountOut.Amount.String(), at)
					sim.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: params.TokenAmountIn,
						TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
					for path, value := range swap.State {
						want[path] = value
						if value == "" {
							delete(want, path)
						}
					}
					require.Equal(t, want, stateValues(t, sim), at)
				}
			}
			assert.Equal(t, start, stateValues(t, orig), "a swap on a clone changed the original")
		})
	}
}

// hintChangesNothing checks that the swap with the hint of the walls it fills returns what the unhinted one returns:
// the same output, fee, hint and state after, or the same revert.
func hintChangesNothing(t *testing.T, sim *PoolSimulator, token0Out bool, amountIn, at string) {
	in := uint256.MustFromDecimal(amountIn)
	unhinted, err := sdk.SwapExactIn(sim.state, token0Out, in, sim.blockTime())
	if err != nil {
		return
	}
	hinted, err := sdk.SwapExactInHint(sim.state, token0Out, in, sim.blockTime(), unhinted.KStar)
	require.NoError(t, err, at)
	require.Equal(t, unhinted.AmountOut, hinted.AmountOut, at)
	require.Equal(t, unhinted.Fee, hinted.Fee, at)
	require.Equal(t, unhinted.KStar, hinted.KStar, at)
	a, err := json.Marshal(&unhinted.Post)
	require.NoError(t, err, at)
	b, err := json.Marshal(&hinted.Post)
	require.NoError(t, err, at)
	require.JSONEq(t, string(a), string(b), at)
}

// The gas estimate against what a route paid for each swap, each input pulled just before its swap, on states of the
// three pairs none of which the estimate was fitted on, the first swaps of the transactions and the later ones apart: on
// this fixture, each median reads at most 1% high and 3% low, half of the estimates are within 3% of the gas paid, at
// most 2% read more than 10% high and 3% more than 15% low, and none is 30% off.
func TestPoolSimulator_Gas(t *testing.T) {
	t.Parallel()
	var first, later []float64
	for _, c := range casesIn(t, "testdata/gas.jsonl") {
		orig := c.simulator(t)
		for i, tx := range c.Txs {
			sim := orig.CloneState().(*PoolSimulator)
			sim.quoteAt = tx.Time
			for j, swap := range tx.Swaps {
				at := fmt.Sprintf("%s, transaction %d swap %d", c.Name, i, j)
				params := amountOutParams(sim, swap.Token0Out, swap.AmountIn)
				res, err := sim.CalcAmountOut(params)
				require.NoError(t, err, at)
				require.Equal(t, swap.AmountOut, res.TokenAmountOut.Amount.String(), at)
				e := float64(res.Gas)/float64(swap.Gas) - 1
				assert.True(t, -0.3 < e && e < 0.3, "%s: estimated %d, paid %d", at, res.Gas, swap.Gas)
				if j == 0 {
					first = append(first, e)
				} else {
					later = append(later, e)
				}
				sim.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: params.TokenAmountIn,
					TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
			}
		}
	}
	for name, errs := range map[string][]float64{"first swaps": first, "later swaps": later} {
		misses := make([]float64, len(errs))
		var high, low int
		for i, e := range errs {
			misses[i] = math.Abs(e)
			if e > 0.10 {
				high++
			} else if e < -0.15 {
				low++
			}
		}
		slices.Sort(errs)
		slices.Sort(misses)
		median, n := errs[len(errs)/2], float64(len(errs))
		t.Logf("%s: %d, median %.4f, median miss %.4f, %.4f more than 10%% high, %.4f more than 15%% low", name, len(errs),
			median, misses[len(misses)/2], float64(high)/n, float64(low)/n)
		assert.True(t, -0.03 <= median && median <= 0.01, "%s: median error %.4f", name, median)
		assert.Less(t, misses[len(misses)/2], 0.03, "%s: median miss", name)
		assert.LessOrEqual(t, float64(high)/n, 0.02, "%s: more than 10%% high", name)
		assert.LessOrEqual(t, float64(low)/n, 0.03, "%s: more than 15%% low", name)
	}
}

// stateValues is the simulator's state as values by path, ticks named by their number.
func stateValues(t testing.TB, sim *PoolSimulator) map[string]string {
	raw, err := json.Marshal(sim.state)
	require.NoError(t, err)
	var state map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	require.NoError(t, dec.Decode(&state))
	delete(state, "ReadAt")
	values := map[string]string{}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch v := v.(type) {
		case nil:
		case map[string]any:
			for k, x := range v {
				if k != "Tick" {
					walk(path+"."+k, x)
				}
			}
		case []any:
			for i, x := range v {
				if m, ok := x.(map[string]any); ok && m["Tick"] != nil {
					walk(fmt.Sprintf("%s.tick%s", path, m["Tick"]), x)
				} else {
					walk(fmt.Sprintf("%s.%d", path, i), x)
				}
			}
		default:
			values[strings.TrimPrefix(path, ".")] = fmt.Sprint(v)
		}
	}
	walk("", state)
	return values
}

func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	for _, c := range chainCases(t)[:3] { // the three live pairs
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			testutil.TestCalcAmountIn(t, c.simulator(t))
		})
	}
}

// An output past what the pair can deliver is filled up to the end of a run of inputs the pair accepts: the input after
// the one returned is refused, or delivers no more.
func TestPoolSimulator_CalcAmountInCapped(t *testing.T) {
	t.Parallel()
	for _, c := range chainCases(t)[:3] { // the three live pairs
		sim := c.simulator(t)
		for out := range 2 {
			tokenIn, tokenOut, all := sim.Info.Tokens[1-out], sim.Info.Tokens[out], sim.GetReserves()[out]
			res, err := sim.CalcAmountIn(pool.CalcAmountInParams{TokenAmountOut: pool.TokenAmount{Token: tokenOut, Amount: all},
				TokenIn: tokenIn})
			require.NoError(t, err, c.Name)
			require.NotNil(t, res.RemainingTokenAmountOut, c.Name)
			filled := new(big.Int).Sub(all, res.RemainingTokenAmountOut.Amount)
			at, err := sim.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: *res.TokenAmountIn, TokenOut: tokenOut})
			require.NoError(t, err, c.Name)
			require.Equal(t, filled, at.TokenAmountOut.Amount, c.Name)
			next, err := sim.CalcAmountOut(pool.CalcAmountOutParams{TokenOut: tokenOut, TokenAmountIn: pool.TokenAmount{
				Token: tokenIn, Amount: new(big.Int).Add(res.TokenAmountIn.Amount, big.NewInt(1))}})
			if err == nil {
				assert.LessOrEqual(t, next.TokenAmountOut.Amount.Cmp(filled), 0, "%s: one unit more delivers %s, %s filled", c.Name,
					next.TokenAmountOut.Amount, filled)
			}
		}
	}
}

func TestPoolSimulator_CloneIsolation(t *testing.T) {
	t.Parallel()
	sim := chainCases(t)[0].simulator(t)
	testutil.TestCloneIsolation(t, sim, map[string]testutil.CloneOp{
		"swaps": testutil.SwapOp(amountOutParams(sim, true, "1000000"), amountOutParams(sim, false, "1000000")),
	})
}

func TestPoolSimulator_Refusals(t *testing.T) {
	t.Parallel()
	c := chainCases(t)[0]
	sim := c.simulator(t)
	other := amountOutParams(sim, true, "1")
	other.TokenOut = "0x0000000000000000000000000000000000000001"
	for _, params := range []pool.CalcAmountOutParams{other, amountOutParams(sim, true, "0"), amountOutParams(sim, true, "-1"),
		amountOutParams(sim, true, "340282366920938463463374607431768211456")} { // 2^128
		_, err := sim.CalcAmountOut(params)
		assert.Error(t, err)
		_, err = sim.CalcAmountIn(pool.CalcAmountInParams{TokenAmountOut: params.TokenAmountIn, TokenIn: params.TokenOut})
		assert.Error(t, err)
	}

	// a pair that holds less than the output cannot pay it
	params := amountOutParams(sim, true, "1000000")
	res, err := sim.CalcAmountOut(params)
	require.NoError(t, err)
	short := *sim.state
	short.Token[0].BalanceOf.SetFromBig(res.TokenAmountOut.Amount)
	sim.state = &short
	_, err = sim.CalcAmountOut(params)
	assert.NoError(t, err)
	short.Token[0].BalanceOf.SubUint64(&short.Token[0].BalanceOf, 1)
	_, err = sim.CalcAmountOut(params)
	assert.ErrorIs(t, err, revert.ErrOutputNotHeld)

	p := c.Pool
	p.Extra = strings.Replace(p.Extra, `"codehash":"0xd1`, `"codehash":"0xd2`, 1)
	_, err = NewPoolSimulator(p)
	assert.ErrorIs(t, err, ErrUnsupportedImplementation)
	p.Extra = "{}"
	_, err = NewPoolSimulator(p)
	assert.ErrorIs(t, err, ErrStateMissing)
}

func BenchmarkCalcAmountOut(b *testing.B) {
	for _, c := range chainCases(b) {
		b.Run(c.Name, func(b *testing.B) {
			sim := c.simulator(b)
			params := amountOutParams(sim, true, "1000000")
			for b.Loop() {
				_, _ = sim.CalcAmountOut(params)
			}
		})
	}
}
