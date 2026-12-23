package algebrav1

import (
	"math/rand"
	"testing"

	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The quoter's value quotes are the IPoolSim adapter's CalcAmtOut values, errors included, on a sampler's grids
// (increasing, decreasing, shuffled, back and forth), on one quoter for both directions, with full quotes between.
func TestAmtOutQuoterValueMatchesCalcAmtOut(t *testing.T) {
	rng := rand.New(rand.NewSource(23))
	var quotes, valid int
	for i := range testutil.Rounds(300) {
		p := randomAmtOutQuoterPool(t, rng)
		sim := pool.AsIPoolSim(p)
		for _, in := range []string{"a", "b"} {
			out := map[string]string{"a": "b", "b": "a"}[in]
			for _, grid := range testutil.AmtOutGrids(rng, 1+rng.Intn(200)) {
				q := pool.NewAmtOutQuoter(sim, in, out).(*SwapCheckpoints)
				for _, x := range grid {
					tin, tout := in, out
					if rng.Intn(10) == 0 {
						tin, tout = out, in
					}
					param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: tin, Amount: x}, TokenOut: tout}
					want, werr := sim.CalcAmtOut(param)
					if rng.Intn(5) == 0 {
						got, gerr := q.CalcAmtOut(param)
						require.Equal(t, werr == nil, gerr == nil)
						require.Equal(t, want, got)
					}
					v, verr := q.CalcAmtOutValue(param)
					if d := testutil.AmtOutValueDiff(want, werr, v, verr); d != "" {
						t.Fatalf("pool %d %s %s->%s: %s", i, x.Dec(), tin, tout, d)
					}
					quotes++
					if v.IsValid() {
						valid++
					}
				}
			}
		}
	}
	t.Logf("%d value quotes, %d valid", quotes, valid)
	require.Greater(t, valid, quotes/8)
}

// A value quote builds no result, and works the price limit out once per direction: fewer allocations than
// CalcAmtOut's on the same walked quoter.
func TestAmtOutQuoterValueAllocatesLess(t *testing.T) {
	rng := rand.New(rand.NewSource(5))
	var checked int
	for checked < 20 {
		p := randomAmtOutQuoterPool(t, rng)
		q := pool.NewAmtOutQuoter(pool.AsIPoolSim(p), "a", "b").(*SwapCheckpoints)
		param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: "a",
			Amount: *new(uint256.Int).Lsh(uint256.NewInt(1), uint(10+rng.Intn(80)))}, TokenOut: "b"}
		if v, err := q.CalcAmtOutValue(param); err != nil || !v.IsValid() {
			continue
		}
		value := testutil.Allocs(50, func() { _, _ = q.CalcAmtOutValue(param) })
		full := testutil.Allocs(50, func() { _, _ = q.CalcAmtOut(param) })
		require.LessOrEqual(t, value, full-2, "value %v, full %v", value, full)
		checked++
	}
}

// The price limit is worked out once per direction and is getSqrtPriceLimit's.
func TestSwapCheckpointsPriceLimit(t *testing.T) {
	p := randomAmtOutQuoterPool(t, rand.New(rand.NewSource(9)))
	q := &SwapCheckpoints{p: p}
	for _, zeroToOne := range []bool{false, true, true, false} {
		got, err := q.priceLimit(zeroToOne)
		require.NoError(t, err)
		var want = got
		want.Clear()
		require.NoError(t, p.getSqrtPriceLimit(zeroToOne, &want))
		require.Equal(t, want, got)
	}
	require.Equal(t, [2]bool{true, true}, q.have)
}

// A price limit that cannot be worked out is getSqrtPriceLimit's error, cached and the same on every ask, and the
// value quote's error is CalcAmtOut's.
func TestSwapCheckpointsPriceLimitError(t *testing.T) {
	p := randomAmtOutQuoterPool(t, rand.New(rand.NewSource(9)))
	p.tickMin = -887273 // below the smallest tick
	var want v3Utils.Uint160
	werr := p.getSqrtPriceLimit(true, &want)
	require.Error(t, werr)
	sim := pool.AsIPoolSim(p)
	q := pool.NewAmtOutQuoter(sim, "a", "b").(*SwapCheckpoints)
	for range 2 {
		_, err := q.priceLimit(true)
		require.Equal(t, werr, err)
		param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: "a", Amount: *uint256.NewInt(1000)},
			TokenOut: "b"}
		res, rerr := sim.CalcAmtOut(param)
		v, verr := q.CalcAmtOutValue(param)
		require.Error(t, verr)
		require.Empty(t, testutil.AmtOutValueDiff(res, rerr, v, verr))
	}
}
