package dexT1

import (
	"encoding/json"
	"math/big"
	"math/rand"
	"sync"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// Differential tests: the optimised quote path must match the frozen pre-round-9 oracle
// (reference_test.go) wei-for-wei on amounts, errors, carried SwapInfo and post-UpdateBalance state.

func diffSims(t *testing.T, fixture string) (*PoolSimulator, *PoolSimulator) {
	var ep entity.Pool
	require.NoError(t, json.Unmarshal([]byte(fixture), &ep))
	// The bsc snapshots are user-paused on-chain; clear the pause bits so the differential exercises
	// the evolve math (pause rejection itself is covered by TestEvolve_UserPaused).
	ep = bscSetPauseMode(t, ep, 0)
	a, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	b, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	return a, b
}

func diffJSON(t *testing.T, v any) string {
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// diffQuote quotes on both sims, compares the results, checks quote purity, and optionally applies
// UpdateBalance on both and compares the full resulting state.
func diffQuote(t *testing.T, a, b *PoolSimulator, tokenIn string, amt *big.Int, apply bool) {
	t.Helper()
	param := pool.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: tokenIn, Amount: amt},
		TokenOut:      lo.Ternary(tokenIn == a.Info.Tokens[0], a.Info.Tokens[1], a.Info.Tokens[0]),
	}
	beforeA := diffJSON(t, a.ChainState) + diffJSON(t, a.CollateralReserves) + diffJSON(t, a.DexLimits)
	beforeB := diffJSON(t, b.ChainState) + diffJSON(t, b.CollateralReserves) + diffJSON(t, b.DexLimits)
	ra, ea := a.CalcAmountOut(param)
	rb, eb := refCalcAmountOut(b, param)
	require.Equal(t, beforeA, diffJSON(t, a.ChainState)+diffJSON(t, a.CollateralReserves)+diffJSON(t, a.DexLimits),
		"CalcAmountOut mutated the simulator")
	require.Equal(t, beforeB, diffJSON(t, b.ChainState)+diffJSON(t, b.CollateralReserves)+diffJSON(t, b.DexLimits))
	require.Equal(t, ea == nil, eb == nil, "error mismatch for %s in %s: opt=%v ref=%v", tokenIn, amt, ea, eb)
	if ea != nil {
		require.Equal(t, eb.Error(), ea.Error())
		return
	}
	require.Equal(t, rb.TokenAmountOut.Amount.String(), ra.TokenAmountOut.Amount.String())
	require.Equal(t, rb.Fee.Amount.String(), ra.Fee.Amount.String())
	sa, sb := ra.SwapInfo.(SwapInfo), rb.SwapInfo.(SwapInfo)
	require.Equal(t, diffJSON(t, sb.NewChainState), diffJSON(t, sa.NewChainState))
	if !apply {
		return
	}
	a.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: param.TokenAmountIn, TokenAmountOut: *ra.TokenAmountOut, SwapInfo: ra.SwapInfo})
	refUpdateBalance(b, pool.UpdateBalanceParams{TokenAmountIn: param.TokenAmountIn, TokenAmountOut: *rb.TokenAmountOut, SwapInfo: rb.SwapInfo})
	require.Equal(t, diffJSON(t, b.ChainState), diffJSON(t, a.ChainState))
	require.Equal(t, diffJSON(t, b.CollateralReserves), diffJSON(t, a.CollateralReserves))
	require.Equal(t, diffJSON(t, b.DebtReserves), diffJSON(t, a.DebtReserves))
	require.Equal(t, diffJSON(t, b.DexLimits), diffJSON(t, a.DexLimits))
	for i := range a.Info.Reserves {
		require.Equal(t, b.Info.Reserves[i].String(), a.Info.Reserves[i].String())
	}
}

func diffAmounts() []*big.Int {
	amts := []*big.Int{
		big.NewInt(0), big.NewInt(1), big.NewInt(99), big.NewInt(100), big.NewInt(1000),
		big.NewInt(1e6), big.NewInt(1e12), big.NewInt(1e15), big.NewInt(1e18), bignumber.TenPowInt(21),
	}
	for _, p := range []uint{96, 128} {
		v := new(big.Int).Lsh(big.NewInt(1), p)
		amts = append(amts, new(big.Int).Sub(v, big.NewInt(1)), v, new(big.Int).Add(v, big.NewInt(1)))
	}
	return amts
}

func TestDifferential_FixturesAmountsBothDirections(t *testing.T) {
	t.Parallel()
	for _, fx := range []string{chainFixturePool, bscFixture0, bscFixture1} {
		a, b := diffSims(t, fx)
		for _, amt := range diffAmounts() {
			for _, tok := range a.Info.Tokens {
				diffQuote(t, a, b, tok, amt, false)
			}
		}
	}
}

func TestDifferential_SmartPoolFlags(t *testing.T) {
	t.Parallel()
	for _, fx := range []string{chainFixturePool, bscFixture0, bscFixture1} {
		for _, flags := range [][2]bool{{true, true}, {true, false}, {false, true}, {false, false}} {
			a, b := diffSims(t, fx)
			for _, s := range []*PoolSimulator{a, b} {
				s.ChainState.ColEnabled, s.ChainState.DebtEnabled = flags[0], flags[1]
			}
			for _, amt := range []*big.Int{big.NewInt(1e15), big.NewInt(1e18), bignumber.TenPowInt(21)} {
				for _, tok := range a.Info.Tokens {
					diffQuote(t, a, b, tok, amt, true)
				}
			}
		}
	}
}

func TestDifferential_OldModuleToggle(t *testing.T) {
	t.Parallel()
	for _, fx := range []string{chainFixturePool, bscFixture0, bscFixture1} {
		for _, old := range []bool{false, true} {
			a, b := diffSims(t, fx)
			a.ChainState.OldModule, b.ChainState.OldModule = old, old
			for _, amt := range []*big.Int{big.NewInt(1e14), big.NewInt(1e18), bignumber.TenPowInt(20)} {
				for _, tok := range a.Info.Tokens {
					diffQuote(t, a, b, tok, amt, true)
				}
			}
		}
	}
}

func TestDifferential_RandomAmounts(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(9))
	for _, fx := range []string{chainFixturePool, bscFixture0, bscFixture1} {
		a, b := diffSims(t, fx)
		for i := 0; i < 200; i++ {
			var amt *big.Int
			switch rng.Intn(4) {
			case 0:
				amt = big.NewInt(rng.Int63n(1e9))
			case 1:
				amt = new(big.Int).SetUint64(rng.Uint64())
			case 2:
				amt = new(big.Int).Lsh(new(big.Int).SetUint64(rng.Uint64()), uint(rng.Intn(64)))
			default:
				amt = new(big.Int).Lsh(big.NewInt(1), uint(90+rng.Intn(40)))
			}
			diffQuote(t, a, b, a.Info.Tokens[rng.Intn(2)], amt, false)
		}
	}
}

func TestDifferential_ThreeSwapReuseSequences(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(99))
	for _, fx := range []string{chainFixturePool, bscFixture0, bscFixture1} {
		for seq := 0; seq < 10; seq++ {
			a, b := diffSims(t, fx)
			for step := 0; step < 3; step++ {
				amt := new(big.Int).SetUint64(rng.Uint64()%1e18 + 1e12)
				diffQuote(t, a, b, a.Info.Tokens[(seq+step)%2], amt, true)
			}
		}
	}
}

// TestDifferential_EvolveFastDirect compares evolveFast against the frozen big.Int evolve on random
// deltas, skipping only inputs where the fast path explicitly falls back. This proves the fast
// path itself (not the fallback) reproduces the oracle.
func TestDifferential_EvolveFastDirect(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(999))
	randAmt := func() *big.Int {
		switch rng.Intn(4) {
		case 0:
			return big.NewInt(rng.Int63n(1e6))
		case 1:
			return new(big.Int).SetUint64(rng.Uint64())
		case 2:
			return new(big.Int).Lsh(new(big.Int).SetUint64(rng.Uint64()), uint(rng.Intn(64)))
		default:
			return new(big.Int).Lsh(big.NewInt(1), uint(90+rng.Intn(33)))
		}
	}
	for _, fx := range []string{chainFixturePool, bscFixture0, bscFixture1} {
		for _, old := range []bool{false, true} {
			var ep entity.Pool
			require.NoError(t, json.Unmarshal([]byte(fx), &ep))
			ep = bscSetPauseMode(t, ep, 0)
			sim, err := NewPoolSimulator(ep)
			require.NoError(t, err)
			cs := sim.ChainState
			cs.OldModule = old
			fast := 0
			for i := 0; i < 400; i++ {
				dir := rng.Intn(2) == 0
				amountIn, dep, pay, oc, od := randAmt(), randAmt(), randAmt(), randAmt(), randAmt()
				want, werr := cs.refEvolve(dir, amountIn, dep, pay, oc, od)
				got, gerr := cs.evolveFast(dir, amountIn, dep, pay, oc, od)
				fast++
				require.Equal(t, werr == nil, gerr == nil, "evolve error mismatch: opt=%v ref=%v", gerr, werr)
				if werr != nil {
					require.Equal(t, werr.Error(), gerr.Error())
					continue
				}
				require.Equal(t, diffJSON(t, want), diffJSON(t, got))
			}
			require.Greater(t, fast, 100, "fast path barely exercised for fixture (old=%v)", old)
		}
	}
}

// TestDifferential_ConcurrentQuotes pins quote purity: concurrent quotes on one simulator must all return
// the serial result and never race on the cached decode (run with -race).
func TestDifferential_ConcurrentQuotes(t *testing.T) {
	t.Parallel()
	a, b := diffSims(t, chainFixturePool)
	type qr struct {
		out string
		err string
	}
	serial := make([]qr, 8)
	amts := []*big.Int{big.NewInt(1e15), big.NewInt(1e18), bignumber.TenPowInt(20), big.NewInt(1e17)}
	for i := range serial {
		param := pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: a.Info.Tokens[i%2], Amount: amts[i%4]},
			TokenOut:      a.Info.Tokens[(i+1)%2],
		}
		r, err := refCalcAmountOut(b, param)
		if err != nil {
			serial[i].err = err.Error()
		} else {
			serial[i].out = r.TokenAmountOut.Amount.String()
		}
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				idx := (g + i) % 8
				param := pool.CalcAmountOutParams{
					TokenAmountIn: pool.TokenAmount{Token: a.Info.Tokens[idx%2], Amount: amts[idx%4]},
					TokenOut:      a.Info.Tokens[(idx+1)%2],
				}
				r, err := a.CalcAmountOut(param)
				if err != nil {
					if err.Error() != serial[idx].err {
						t.Errorf("concurrent err mismatch: %v vs %s", err, serial[idx].err)
					}
				} else if r.TokenAmountOut.Amount.String() != serial[idx].out {
					t.Errorf("concurrent out mismatch: %s vs %s", r.TokenAmountOut.Amount, serial[idx].out)
				}
			}
		}(g)
	}
	wg.Wait()
}
