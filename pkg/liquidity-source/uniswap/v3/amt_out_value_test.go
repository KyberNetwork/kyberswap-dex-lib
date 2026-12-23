package uniswapv3

import (
	"math/rand"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// randomQuoterSim is randomLadderPool's pool as a simulator of tokens a and b, with random reserves that some
// quotes exceed; nil when the ladder has none.
func randomQuoterSim(t testing.TB, rng *rand.Rand) *PoolSimulator {
	t.Helper()
	p := randomLadderPool(t, rng)
	if p == nil {
		return nil
	}
	tick := p.TickCurrent
	ent := entity.Pool{
		Address:  "pool",
		Exchange: "uniswapv3",
		Type:     DexTypeUniswapV3,
		SwapFee:  float64(p.Fee),
		Tokens:   []*entity.PoolToken{{Address: "a"}, {Address: "b"}},
		Reserves: entity.PoolReserves{
			randBelow(rng, new(uint256.Int).Lsh(uint256.NewInt(1), uint(1+rng.Intn(120)))).Dec(),
			randBelow(rng, new(uint256.Int).Lsh(uint256.NewInt(1), uint(1+rng.Intn(120)))).Dec(),
		},
	}
	sim, err := NewPoolSimulatorWithExtra(ent, &ExtraTickU256{Liquidity: &p.Liquidity,
		SqrtPriceX96: &p.SqrtRatioX96, TickSpacing: uint64(p.TickSpacing), Tick: &tick, Ticks: p.Ticks},
		SimulatorConfig{})
	require.NoError(t, err)
	return sim
}

// The amount-out quoter's value quotes are CalcAmtOut's values, errors included, on a sampler's grids (increasing,
// decreasing, shuffled, back and forth) in both directions, its own and the other one, and interleaved with full
// quotes on the same quoter.
func TestAmtOutQuoterValueMatchesCalcAmtOut(t *testing.T) {
	rng := rand.New(rand.NewSource(17))
	var quotes, valid int
	for range testutil.Rounds(200) {
		sim := randomQuoterSim(t, rng)
		if sim == nil {
			continue
		}
		for _, dir := range [][2]string{{"a", "b"}, {"b", "a"}} {
			for _, grid := range testutil.AmtOutGrids(rng, 1+rng.Intn(130)) {
				q := pool.NewAmtOutQuoter(sim, dir[0], dir[1]).(*AmtOutQuoter)
				for _, x := range grid {
					in, out := dir[0], dir[1]
					if rng.Intn(10) == 0 {
						in, out = out, in
					}
					params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: x}, TokenOut: out}
					want, werr := sim.CalcAmtOut(params)
					if rng.Intn(5) == 0 { // a full quote on the same quoter, between value quotes
						got, gerr := q.CalcAmtOut(params)
						require.Equal(t, werr, gerr)
						require.Equal(t, want, got)
					}
					v, verr := q.CalcAmtOutValue(params)
					if d := testutil.AmtOutValueDiff(want, werr, v, verr); d != "" {
						t.Fatalf("%s %s->%s: %s", x.Dec(), in, out, d)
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

// A value quote on walked checkpoints builds no result: no allocation, where CalcAmtOut makes its result.
func TestAmtOutQuoterValueAllocatesNothing(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	var checked int
	for checked < 20 {
		sim := randomQuoterSim(t, rng)
		if sim == nil {
			continue
		}
		q := pool.NewAmtOutQuoter(sim, "a", "b").(*AmtOutQuoter)
		params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: "a",
			Amount: *randBelow(rng, new(uint256.Int).Lsh(uint256.NewInt(1), uint(1+rng.Intn(100))))}, TokenOut: "b"}
		if v, err := q.CalcAmtOutValue(params); err != nil || !v.IsValid() {
			continue
		}
		require.Zero(t, testutil.Allocs(50, func() { _, _ = q.CalcAmtOutValue(params) }))
		require.NotZero(t, testutil.Allocs(50, func() { _, _ = q.CalcAmtOut(params) }))
		checked++
	}
}
