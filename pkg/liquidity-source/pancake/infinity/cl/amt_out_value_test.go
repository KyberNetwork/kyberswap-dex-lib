package cl

import (
	"encoding/json"
	"errors"
	"math/rand"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/int256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The quoter's value quotes are CalcAmtOut's values, errors included, on random states of the sample pool (with and
// without hooks, native flags, on Arc and elsewhere) over a sampler's grids, both directions on one quoter, with full
// quotes between.
func TestAmtOutQuoterValueMatchesCalcAmtOut(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(41)) // seeds 31 and 37 draw a state randomAmtOutQuoterPool cannot build (invalid tick)
	var quotes, valid int
	for range testutil.Rounds(60) {
		p := randomAmtOutQuoterPool(t, rng)
		a, b := p.Info.Tokens[0], p.Info.Tokens[1]
		for _, dir := range [][2]string{{a, b}, {b, a}} {
			for _, grid := range testutil.AmtOutGrids(rng, 1+rng.Intn(140)) {
				q := pool.NewAmtOutQuoter(p, dir[0], dir[1]).(*AmtOutQuoter)
				for _, x := range grid {
					in, out := dir[0], dir[1]
					if rng.Intn(10) == 0 {
						in, out = out, in
					}
					if rng.Intn(50) == 0 {
						x.Clear() // a zero input: the hooked path's own result
					}
					param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: x}, TokenOut: out}
					want, werr := calcOutRecovered(p, param)
					if rng.Intn(5) == 0 {
						got, gerr := calcOutRecovered(q, param)
						require.Equal(t, werr, gerr)
						require.Equal(t, want, got)
					}
					v, verr := q.CalcAmtOutValue(param)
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

// A value quote of a pool with dex-lib's base hook builds no result: no allocation, where CalcAmtOut makes its result.
func TestAmtOutQuoterValueAllocatesNothing(t *testing.T) {
	var ent entity.Pool
	require.NoError(t, json.Unmarshal([]byte(poolData), &ent))
	p, err := NewPoolSimulator(ent, 56)
	require.NoError(t, err)
	require.IsType(t, &BaseHook{}, p.hook)
	a, b := p.Info.Tokens[0], p.Info.Tokens[1]
	q := pool.NewAmtOutQuoter(p, a, b).(*AmtOutQuoter)
	var params pool.CalcAmtOutParams
	for bits := 70; bits > 0; bits -= 5 { // the largest amount the sample pool quotes
		params = pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: a,
			Amount: *new(uint256.Int).Lsh(uint256.NewInt(1), uint(bits))}, TokenOut: b}
		if v, err := q.CalcAmtOutValue(params); err == nil && v.IsValid() {
			break
		}
	}
	v, err := q.CalcAmtOutValue(params)
	require.NoError(t, err)
	require.True(t, v.IsValid())
	require.Zero(t, testutil.Allocs(50, func() { _, _ = q.CalcAmtOutValue(params) }))
	require.GreaterOrEqual(t, testutil.Allocs(50, func() { _, _ = q.CalcAmtOut(params) }), 2.0)
}

// An input past int128 that the v3 swap takes (a full-range position deep enough, reserves that cover its output)
// is CalcAmtOut's error.
func TestAmtOutQuoterValueInt128(t *testing.T) {
	var ent entity.Pool
	require.NoError(t, json.Unmarshal([]byte(poolData), &ent))
	var extra ExtraU256
	require.NoError(t, json.Unmarshal([]byte(ent.Extra), &extra))
	sp := int(extra.TickSpacing)
	lo, hi := uniswapv3.MinTick/sp*sp, uniswapv3.MaxTick/sp*sp
	liq := new(uint256.Int).Lsh(uint256.NewInt(1), 100)
	extra.Ticks = []uniswapv3.TickU256{
		{Index: lo, LiquidityGross: liq, LiquidityNet: int256.MustFromDec(liq.Dec())},
		{Index: hi, LiquidityGross: liq, LiquidityNet: int256.MustFromDec("-" + liq.Dec())},
	}
	cur := 0
	var price uint256.Int
	require.NoError(t, uniswapv3.GetSqrtRatioAtTick(cur, &price))
	extra.Tick, extra.Liquidity, extra.SqrtPriceX96 = &cur, liq, &price
	b, err := json.Marshal(extra)
	require.NoError(t, err)
	ent.Extra = string(b)
	huge := new(uint256.Int).Lsh(uint256.NewInt(1), 200).Dec()
	ent.Reserves = entity.PoolReserves{huge, huge}
	p, err := NewPoolSimulator(ent, 56)
	require.NoError(t, err)
	a, o := p.Info.Tokens[0], p.Info.Tokens[1]
	q := pool.NewAmtOutQuoter(p, a, o).(*AmtOutQuoter)
	var exceeded int
	for _, bits := range []uint{100, 126, 127, 128, 140} {
		params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: a,
			Amount: *new(uint256.Int).Lsh(uint256.NewInt(1), bits)}, TokenOut: o}
		want, werr := p.CalcAmtOut(params)
		v, verr := q.CalcAmtOutValue(params)
		require.Empty(t, testutil.AmtOutValueDiff(want, werr, v, verr), "2^%d", bits)
		if errors.Is(verr, uniswapv4.ErrAmountExceedsInt128) {
			exceeded++
		}
	}
	require.Positive(t, exceeded)
}
