package uniswapv3

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/rand/v2"
	"slices"
	"sort"
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// position is a liquidity position over ticks [lo, hi).
type position struct {
	lo, hi int
	liq    string
}

// positionsPool is a pool of positions at tick cur, its price frac of the way into the tick (0: on the tick).
func positionsPool(tb testing.TB, fee FeeAmount, spacing, cur int, frac float64, ps ...position) *Pool {
	tb.Helper()
	gross, net := map[int]*big.Int{}, map[int]*big.Int{}
	liq := new(big.Int)
	add := func(i int, l *big.Int, sign int) {
		if gross[i] == nil {
			gross[i], net[i] = new(big.Int), new(big.Int)
		}
		gross[i].Add(gross[i], l)
		if sign > 0 {
			net[i].Add(net[i], l)
		} else {
			net[i].Sub(net[i], l)
		}
	}
	for _, p := range ps {
		l, ok := new(big.Int).SetString(p.liq, 10)
		require.True(tb, ok, p.liq)
		add(p.lo, l, 1)
		add(p.hi, l, -1)
		if p.lo <= cur && cur < p.hi {
			liq.Add(liq, l)
		}
	}
	idx := make([]int, 0, len(gross))
	for i := range gross {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	ticks := make([]TickU256, 0, len(idx))
	for _, i := range idx {
		ticks = append(ticks, TickU256{Index: i, LiquidityGross: uint256.MustFromBig(gross[i]),
			LiquidityNet: int256.MustFromDec(net[i].String())})
	}
	var lo, hi, d uint256.Int
	require.NoError(tb, GetSqrtRatioAtTick(cur, &lo))
	require.NoError(tb, GetSqrtRatioAtTick(cur+1, &hi))
	d.Sub(&hi, &lo)
	step, _ := new(big.Float).Mul(new(big.Float).SetInt(d.ToBig()), big.NewFloat(frac)).Int(nil)
	price := lo
	price.Add(&price, uint256.MustFromBig(step))
	p, err := NewPool(fee, price, *uint256.MustFromBig(liq), cur, ticks, spacing)
	require.NoError(tb, err)
	return p
}

func fullRange(spacing int, liq string) position {
	e := MaxTick / spacing * spacing
	return position{-e, e, liq}
}

// randomPool is a pool of a few random positions, the same for the same seed.
func randomPool(tb testing.TB, r *rand.Rand) *Pool {
	spacing := []int{1, 10, 60, 200, 3, 15, 1000, 40000}[r.IntN(8)]
	cur := (r.IntN(200001) - 100000) / spacing * spacing
	var ps []position
	if r.IntN(2) == 0 {
		ps = append(ps, fullRange(spacing, fmt.Sprint(r.Int64N(1e12)+1)))
	}
	e := MaxTick / spacing * spacing
	for n := r.IntN(8) + 1; n > 0; n-- {
		lo := max(-e, cur+(r.IntN(4001)-3000)*spacing)
		hi := min(e, lo+(r.IntN(3000)+1)*spacing)
		if lo < hi {
			ps = append(ps, position{lo, hi, fmt.Sprintf("%d%0*d", r.Int64N(9)+1, r.IntN(22)+2, 0)})
		}
	}
	if len(ps) == 0 {
		ps = append(ps, fullRange(spacing, "1000000"))
	}
	return positionsPool(tb, FeeAmount([]int{100, 500, 3000, 10000}[r.IntN(4)]), spacing, cur, r.Float64(), ps...)
}

// quoterPools are concentrated ranges with a zero-liquidity gap, full-range dust (long float word runs), deep
// full-range pools, ranges that end before the price range does, spacings 1 to 40000, the price at both ends of the
// tick range and on a tick, and random pools.
func quoterPools(t *testing.T) map[string]*Pool {
	e200 := MaxTick / 200 * 200
	out := map[string]*Pool{
		"concentrated gap": positionsPool(t, 3000, 60, 0, 0.37, position{-600, 600, "5000000000000000000"},
			position{-6000, 6000, "200000000000000000"}, position{120, 240, "90000000000000000000"},
			position{12000, 18000, "3000000000000000000"}, position{-30000, -24000, "70000000000000000"}),
		"dust full range":    positionsPool(t, 100, 1, 291969, 0.5, fullRange(1, "4787383")),
		"deep full range":    deepFullRangePool(t),
		"zero liquidity gap": gapPool(t),
		"avax dust":          avaxDustPool(t),
		"ends early": positionsPool(t, 500, 10, 5, 0.9, position{-600, 600, "1000000000000000000"},
			position{-50, 2000, "30000000000000"}),
		"wide spacing": positionsPool(t, 10000, 200, -1000, 0.01, fullRange(200, "123456789012345"),
			position{-1200, -800, "99999999999999999"}),
		"near max tick": positionsPool(t, 3000, 200, e200-300, 0.2, fullRange(200, "1000000000000")),
		"near min tick": positionsPool(t, 3000, 200, -e200+100, 0.6, fullRange(200, "1000000000000")),
		"on a tick": positionsPool(t, 500, 10, 600, 0, position{-600, 600, "7000000000000000"},
			position{600, 1200, "8000000000000000"}, fullRange(10, "1000")),
		"spacing 40000": positionsPool(t, 10000, 40000, 40000, 0.3, fullRange(40000, "123456789012345678"),
			position{-80000, 120000, "1000000000000000000"}),
		"spacing 15": positionsPool(t, 3000, 15, 30, 0.7, fullRange(15, "1000000"),
			position{-1500, 1500, "1000000000000000000"}, position{3000, 4500, "77777777777777777"}),
		"spacing 1 ranges": positionsPool(t, 100, 1, 3, 0.5, position{-3, 4, "10000000000000000000"},
			position{-300, 300, "40000000000"}, fullRange(1, "100")),
		// two float runs of the same dust pool at different liquidity, a range ending inside the first
		"two liquidity runs": positionsPool(t, 100, 1, 0, 0.5, position{-200000, 200000, "1000000000"},
			fullRange(1, "4787383")),
		// liquidity near the uint128 bound: inputs past int128 and up to 2^255 stay in range
		"int128 deep": positionsPool(t, 500, 10, 3, 0.4,
			fullRange(10, "170141183460469231731687303715884105727")),
	}
	r := rand.New(rand.NewPCG(2026, 1))
	for i := range 24 {
		out[fmt.Sprintf("random %d", i)] = randomPool(t, r)
	}
	return out
}

// inputGrid is unit × 1.1^k below 2^200 for units from 1 to 1e18: what a router samples a pool's curve at.
func inputGrid() []uint256.Int {
	var out []uint256.Int
	for _, unit := range []float64{1, 1e3, 1e6, 1e12, 1e18} {
		for x := unit; x < math.Ldexp(1, 200); x *= 1.1 {
			a, _ := new(big.Float).SetFloat64(x).Int(nil)
			out = append(out, *uint256.MustFromBig(a))
		}
	}
	slices.SortFunc(out, func(a, b uint256.Int) int { return a.Cmp(&b) })
	return out
}

// swapDiff says how two GetOutputAmountV2 results differ, "" when they are the same bit for bit, errors included.
func swapDiff(got SwapResult, gerr error, want SwapResult, werr error) string {
	if (werr == nil) != (gerr == nil) || werr != nil && werr.Error() != gerr.Error() {
		return fmt.Sprintf("err %v, want %v", gerr, werr)
	} else if werr == nil && got != want {
		return fmt.Sprintf("\n got  %+v\n want %+v", got, want)
	}
	return ""
}

// quoteAll quotes xs (ascending) with one quoter and checks every result against GetOutputAmountV2.
func quoteAll(t *testing.T, p *Pool, zeroForOne bool, xs []uint256.Int, what string) *ExactInQuoter {
	t.Helper()
	q := p.NewExactInQuoter(zeroForOne)
	for _, x := range xs {
		got, gerr := q.Quote(x)
		want, werr := p.GetOutputAmountV2(zeroForOne, x, uint256.Int{})
		if d := swapDiff(got, gerr, want, werr); d != "" {
			t.Fatalf("%s zeroForOne %v x %s: %s", what, zeroForOne, x.Dec(), d)
		}
	}
	return q
}

func TestExactInQuoterMatchesSwap(t *testing.T) {
	xs := inputGrid()
	for name, p := range quoterPools(t) {
		for _, z := range []bool{true, false} {
			quoteAll(t, p, z, xs, name)
		}
	}
}

// TestExactInQuoterAtStepBoundaries quotes, around every input where the quoter's walk moved on, that input and one
// unit either side, with one quoter for all of them and with a fresh quoter each: where a step turns from partial
// to full.
func TestExactInQuoterAtStepBoundaries(t *testing.T) {
	xs := inputGrid()
	for name, p := range quoterPools(t) {
		for _, z := range []bool{true, false} {
			var bounds []uint256.Int
			q := p.NewExactInQuoter(z)
			for _, x := range xs {
				before := q.spent
				_, _ = q.Quote(x)
				if q.spent != before {
					bounds = append(bounds, q.spent)
				}
			}
			var around []uint256.Int
			one := uint256.NewInt(1)
			for _, b := range bounds {
				var lo, hi uint256.Int
				if !b.IsZero() {
					lo.Sub(&b, one)
					around = append(around, lo)
				}
				hi.Add(&b, one)
				around = append(around, b, hi)
			}
			slices.SortFunc(around, func(a, b uint256.Int) int { return a.Cmp(&b) })
			quoteAll(t, p, z, around, name+" bounds")
			for _, x := range around {
				quoteAll(t, p, z, []uint256.Int{x}, name+" bound alone")
			}
		}
	}
}

func TestExactInQuoterEdgeInputs(t *testing.T) {
	var max256, half, belowHalf uint256.Int
	max256.SetAllOne()
	half.Lsh(uint256.NewInt(1), 255) // reads as a negative amount: dex-lib's exact-out branch
	belowHalf.Sub(&half, uint256.NewInt(1))
	for name, p := range quoterPools(t) {
		for _, z := range []bool{true, false} {
			quoteAll(t, p, z, nil, name+" none")
			quoteAll(t, p, z, []uint256.Int{{}}, name+" zero")
			quoteAll(t, p, z, []uint256.Int{{}, {}, *uint256.NewInt(1)}, name+" zeros")
			quoteAll(t, p, z, []uint256.Int{*uint256.NewInt(1)}, name+" one")
			quoteAll(t, p, z, []uint256.Int{*uint256.NewInt(1e18), *uint256.NewInt(1e18)}, name+" repeated")
			quoteAll(t, p, z, []uint256.Int{belowHalf, half, max256}, name+" huge")
			quoteAll(t, p, z, []uint256.Int{*uint256.NewInt(1e6), belowHalf, half, max256, max256}, name+" to huge")
		}
	}
}

func TestExactInQuoterRejectsDecreasingInput(t *testing.T) {
	p := deepFullRangePool(t)
	q := p.NewExactInQuoter(true)
	_, err := q.Quote(*uint256.NewInt(1e18))
	require.NoError(t, err)
	_, err = q.Quote(*uint256.NewInt(1e18 - 1))
	require.ErrorIs(t, err, ErrInputsNotAscending)
	_, err = q.Quote(uint256.Int{})
	require.ErrorIs(t, err, ErrInputsNotAscending)
	// still usable from the last accepted input on
	got, err := q.Quote(*uint256.NewInt(1e18))
	want, werr := p.GetOutputAmountV2(true, *uint256.NewInt(1e18), uint256.Int{})
	require.Empty(t, swapDiff(got, err, want, werr))
	got, err = q.Quote(*uint256.NewInt(2e18))
	want, werr = p.GetOutputAmountV2(true, *uint256.NewInt(2e18), uint256.Int{})
	require.Empty(t, swapDiff(got, err, want, werr))
}

func TestExactInQuoterNoTicks(t *testing.T) {
	p := &Pool{Fee: 500, TickSpacing: 10, TickCurrent: 5, Liquidity: *uint256.NewInt(1e18)}
	require.NoError(t, GetSqrtRatioAtTick(5, &p.SqrtRatioX96))
	for _, z := range []bool{true, false} {
		quoteAll(t, p, z, []uint256.Int{{}, *uint256.NewInt(5), *uint256.MustFromDecimal("100000000000000000000")}, "no ticks")
	}
}

// An error the walk meets (here a tick list whose liquidity goes below zero) is the swap's for every input that
// reaches it, and the inputs that stop before it still quote.
func TestExactInQuoterErrorMidWalk(t *testing.T) {
	p := positionsPool(t, 500, 10, 0, 0.5, position{-600, 600, "1000000000000000000"})
	p.Ticks = slices.Clone(p.Ticks)
	p.Ticks[0].LiquidityNet = int256.MustFromDec("5000000000000000000")  // crossing -600 down: 1e18 - 5e18 < 0
	p.Ticks[1].LiquidityNet = int256.MustFromDec("-5000000000000000000") // crossing 600 up: 1e18 - 5e18 < 0
	_, werr := p.GetOutputAmountV2(true, *uint256.NewInt(1e18), uint256.Int{})
	require.Error(t, werr, "the fixture must fail deep in the walk")
	quoteAll(t, p, true, inputGrid(), "bad tick")
	quoteAll(t, p, false, inputGrid(), "bad tick")
}

// The pool does not change, and quoters of one pool do not affect each other.
func TestExactInQuoterLeavesPoolAlone(t *testing.T) {
	p := deepFullRangePool(t)
	before := *p
	ticks := slices.Clone(p.Ticks)
	a, b := p.NewExactInQuoter(true), p.NewExactInQuoter(true)
	for _, x := range inputGrid() {
		ra, ea := a.Quote(x)
		rb, eb := b.Quote(x)
		require.Empty(t, swapDiff(ra, ea, rb, eb))
	}
	require.Equal(t, before.SqrtRatioX96, p.SqrtRatioX96)
	require.Equal(t, before.Liquidity, p.Liquidity)
	require.Equal(t, before.TickCurrent, p.TickCurrent)
	require.Equal(t, ticks, p.Ticks)
}

// The quoter's point: over a grid it walks a small part of what the swaps walk one by one.
func TestExactInQuoterSavesSteps(t *testing.T) {
	xs := inputGrid()
	for _, name := range []string{"deep full range", "concentrated gap", "dust full range", "avax dust"} {
		p := quoterPools(t)[name]
		q := quoteAll(t, p, true, xs, name)
		alone := 0
		for _, x := range xs {
			f := p.NewExactInQuoter(true)
			_, _ = f.Quote(x)
			alone += f.steps
		}
		require.Positive(t, q.steps, name)
		require.LessOrEqual(t, 3*q.steps, alone, "%s: %d steps for the grid, %d one by one", name, q.steps, alone)
		t.Logf("%s: %d steps for %d inputs, %d one by one", name, q.steps, len(xs), alone)
	}
}

func FuzzExactInQuoter(f *testing.F) {
	f.Add(uint64(1), true, []byte{1, 2, 3, 4, 5, 6, 7, 8, 200, 1, 2, 3})
	f.Add(uint64(7), false, []byte{255, 255, 255, 255, 255, 255, 255, 255, 90})
	f.Add(uint64(42), true, []byte{0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 1, 64})
	f.Fuzz(func(t *testing.T, seed uint64, zeroForOne bool, raw []byte) {
		p := randomPool(t, rand.New(rand.NewPCG(seed, 2)))
		// each 9 bytes: a 64-bit mantissa and a shift up to 191
		var xs []uint256.Int
		for ; len(raw) >= 9 && len(xs) < 64; raw = raw[9:] {
			var x uint256.Int
			x.SetUint64(binary.BigEndian.Uint64(raw))
			xs = append(xs, *x.Lsh(&x, uint(raw[8])%192))
		}
		slices.SortFunc(xs, func(a, b uint256.Int) int { return a.Cmp(&b) })
		quoteAll(t, p, zeroForOne, xs, "fuzz")
	})
}

// ---------- PoolSimulator.CalcAmtOuts ----------

const tokenA, tokenB = "0x000000000000000000000000000000000000000a", "0x000000000000000000000000000000000000000b"

// simOf is a simulator of p's state with the given reserves and extra fields.
func simOf(t *testing.T, p *Pool, reserves [2]string, tweak func(*ExtraTickU256)) *PoolSimulator {
	t.Helper()
	tick := p.TickCurrent
	extra := ExtraTickU256{Liquidity: p.Liquidity.Clone(), SqrtPriceX96: p.SqrtRatioX96.Clone(),
		TickSpacing: uint64(p.TickSpacing), Tick: &tick, Ticks: p.Ticks}
	if tweak != nil {
		tweak(&extra)
	}
	sim, err := NewPoolSimulatorWithExtra(entity.Pool{
		Address: "0x00000000000000000000000000000000000000cc", Exchange: "uniswapv3", Type: DexTypeUniswapV3,
		SwapFee: float64(p.Fee), Reserves: entity.PoolReserves{reserves[0], reserves[1]},
		Tokens: []*entity.PoolToken{{Address: tokenA}, {Address: tokenB}},
	}, &extra, SimulatorConfig{})
	require.NoError(t, err)
	return sim
}

// simGrid is inputGrid with amounts up to 2^256-1 at the end, the top one repeated.
func simGrid() []uint256.Int {
	var half, top uint256.Int
	half.Lsh(uint256.NewInt(1), 255)
	top.SetAllOne()
	return append(inputGrid(), half, top, top)
}

// resultDiff says how two CalcAmtOut results differ, "" when they are the same, errors included.
func resultDiff(got *pool.CalcAmtOutResult, gerr error, want *pool.CalcAmtOutResult, werr error) string {
	if (werr == nil) != (gerr == nil) || werr != nil && (werr.Error() != gerr.Error() || !errors.Is(gerr, werr)) {
		return fmt.Sprintf("err %v, want %v", gerr, werr)
	} else if werr != nil {
		if got != nil {
			return "a result with the error"
		}
		return ""
	}
	ta := func(a *pool.TokenAmt) string {
		if a == nil {
			return "nil"
		}
		return fmt.Sprintf("%s:%s:%v", a.Token, a.Amount.Dec(), a.AmountUsd)
	}
	gs, ws := got.SwapInfo.(SwapInfo), want.SwapInfo.(SwapInfo)
	g := fmt.Sprintf("out %s rest %s gas %d info %s %s %s %d", ta(got.TokenAmountOut),
		ta(got.RemainingTokenAmountIn), got.Gas, gs.RemainingAmountIn.Dec(), gs.NextStateSqrtRatioX96.Dec(),
		gs.NextStateLiquidity.Dec(), gs.NextStateTickCurrent)
	w := fmt.Sprintf("out %s rest %s gas %d info %s %s %s %d", ta(want.TokenAmountOut),
		ta(want.RemainingTokenAmountIn), want.Gas, ws.RemainingAmountIn.Dec(), ws.NextStateSqrtRatioX96.Dec(),
		ws.NextStateLiquidity.Dec(), ws.NextStateTickCurrent)
	if g != w {
		return "\n got  " + g + "\n want " + w
	}
	return ""
}

// checkQuotes quotes amounts with CalcAmtOuts and each with CalcAmtOut, and fails on any difference. It returns the
// number of successful quotes.
func checkQuotes(t *testing.T, sim *PoolSimulator, tokenIn, tokenOut string, amounts []uint256.Int, what string) int {
	t.Helper()
	param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: tokenIn}, TokenOut: tokenOut}
	quotes, err := sim.CalcAmtOuts(param, amounts)
	require.NoError(t, err, what)
	require.Len(t, quotes, len(amounts), what)
	ok := 0
	for i, a := range amounts {
		param.TokenAmountIn.Amount = a
		want, werr := sim.CalcAmtOut(param)
		if d := resultDiff(quotes[i].Result, quotes[i].Err, want, werr); d != "" {
			t.Fatalf("%s %s->%s x %s: %s", what, tokenIn, tokenOut, a.Dec(), d)
		}
		if werr == nil {
			ok++
		}
	}
	return ok
}

func TestCalcAmtOutsMatchesCalcAmtOut(t *testing.T) {
	xs := simGrid()
	big1e30 := "1000000000000000000000000000000"
	for name, p := range quoterPools(t) {
		for _, reserves := range [][2]string{{big1e30, big1e30}, {"1000000000000000000", "5000000000000"}} {
			sim := simOf(t, p, reserves, nil)
			for _, dir := range [][2]string{{tokenA, tokenB}, {tokenB, tokenA}} {
				checkQuotes(t, sim, dir[0], dir[1], xs, name)
			}
		}
	}
}

// Every error CalcAmtOut gives: zero output, a reserve the output passes, a token the pool does not hold, a
// restricted buy and a per-tx cap on either leg.
func TestCalcAmtOutsErrors(t *testing.T) {
	p := deepFullRangePool(t)
	xs := simGrid()
	plain := simOf(t, p, [2]string{"1000000000000000000", "1000000000000000000"}, nil)
	n := checkQuotes(t, plain, tokenA, tokenB, xs, "reserve cut")
	require.Positive(t, n)
	require.Less(t, n, len(xs))
	require.Zero(t, checkQuotes(t, plain, tokenA, "0x0000000000000000000000000000000000000ddd", xs, "foreign out"))
	require.Zero(t, checkQuotes(t, plain, "0x0000000000000000000000000000000000000ddd", tokenB, xs, "foreign in"))
	restricted := simOf(t, p, [2]string{"1", "1"}, func(e *ExtraTickU256) { e.BuyRestrictedToken = tokenB })
	require.Zero(t, checkQuotes(t, restricted, tokenA, tokenB, xs, "buy restricted"))
	checkQuotes(t, restricted, tokenB, tokenA, xs, "sell of the restricted token")
	for _, leg := range []string{tokenA, tokenB} {
		capped := simOf(t, p, [2]string{"1" + "000000000000000000000000000000", "1" + "000000000000000000000000000000"},
			func(e *ExtraTickU256) { e.MaxTxToken, e.MaxTxAmount = leg, big.NewInt(1e15) })
		for _, dir := range [][2]string{{tokenA, tokenB}, {tokenB, tokenA}} {
			n := checkQuotes(t, capped, dir[0], dir[1], xs, "max tx "+leg)
			require.Positive(t, n)
			require.Less(t, n, len(xs))
		}
	}
	// a quote rounding to zero output
	checkQuotes(t, plain, tokenA, tokenB, []uint256.Int{{}, *uint256.NewInt(1), *uint256.NewInt(2)}, "dust")
}

func TestCalcAmtOutsInvalidAmounts(t *testing.T) {
	sim := simOf(t, deepFullRangePool(t), [2]string{"1", "1"}, nil)
	param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: tokenA}, TokenOut: tokenB}
	quotes, err := sim.CalcAmtOuts(param, []uint256.Int{*uint256.NewInt(2), *uint256.NewInt(1)})
	require.ErrorIs(t, err, pool.ErrInvalidAmountsIn)
	require.Nil(t, quotes)
	quotes, err = sim.CalcAmtOuts(param, nil)
	require.NoError(t, err)
	require.Empty(t, quotes)
	// param.TokenAmountIn.Amount is ignored
	param.TokenAmountIn.Amount.SetUint64(5)
	quotes, err = sim.CalcAmtOuts(param, []uint256.Int{*uint256.NewInt(1e9)})
	require.NoError(t, err)
	require.Len(t, quotes, 1)
	param.TokenAmountIn.Amount.SetUint64(1e9)
	want, werr := sim.CalcAmtOut(param)
	require.Empty(t, resultDiff(quotes[0].Result, quotes[0].Err, want, werr))
}

// Results own their numbers: changing one changes no other result and not the pool, and UpdateState with a quote's
// SwapInfo leaves the pool where CalcAmtOut's would.
func TestCalcAmtOutsResultsIndependent(t *testing.T) {
	big1e30 := "1000000000000000000000000000000"
	sim := simOf(t, deepFullRangePool(t), [2]string{big1e30, big1e30}, nil)
	amounts := []uint256.Int{*uint256.NewInt(1e18), *uint256.NewInt(1e18), *uint256.MustFromDecimal("1000000000000000000000")}
	param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: tokenA}, TokenOut: tokenB}
	quotes, err := sim.CalcAmtOuts(param, amounts)
	require.NoError(t, err)
	for _, q := range quotes {
		require.NoError(t, q.Err)
	}
	want := quotes[1].Result.TokenAmountOut.Amount
	quotes[0].Result.TokenAmountOut.Amount.SetUint64(1)
	quotes[0].Result.SwapInfo.(SwapInfo).NextStateSqrtRatioX96.SetOne()
	require.Equal(t, want, quotes[1].Result.TokenAmountOut.Amount)
	require.NotEqual(t, uint64(1), quotes[1].Result.SwapInfo.(SwapInfo).NextStateSqrtRatioX96.Uint64())
	price := sim.V3Pool.SqrtRatioX96

	param.TokenAmountIn.Amount = amounts[2]
	single, err := sim.CalcAmtOut(param)
	require.NoError(t, err)
	a, b := sim.CloneState().(*PoolSimulator), sim.CloneState().(*PoolSimulator)
	a.UpdateState(pool.UpdateStateParams{TokenAmountIn: pool.TokenAmt{Token: tokenA, Amount: amounts[2]},
		TokenAmountOut: *quotes[2].Result.TokenAmountOut, SwapInfo: quotes[2].Result.SwapInfo})
	b.UpdateState(pool.UpdateStateParams{TokenAmountIn: pool.TokenAmt{Token: tokenA, Amount: amounts[2]},
		TokenAmountOut: *single.TokenAmountOut, SwapInfo: single.SwapInfo})
	require.Equal(t, b.V3Pool.SqrtRatioX96, a.V3Pool.SqrtRatioX96)
	require.Equal(t, b.V3Pool.Liquidity, a.V3Pool.Liquidity)
	require.Equal(t, b.V3Pool.TickCurrent, a.V3Pool.TickCurrent)
	require.Equal(t, b.Info.Reserves, a.Info.Reserves)
	require.Equal(t, price, sim.V3Pool.SqrtRatioX96, "quoting does not move the pool")
}

func TestCalcAmtOutsOwner(t *testing.T) {
	sim := simOf(t, deepFullRangePool(t), [2]string{"1", "1"}, nil)
	assert.Equal(t, pool.IPoolSim(sim), sim.MultiAmtOutSimulator())
}

// ---------- benchmarks: 140 ascending inputs, one by one and at once ----------

// benchInputs is n inputs from 1e12 up by factor: a router's samples of one pool direction's curve.
func benchInputs(n int, factor float64) []uint256.Int {
	out := make([]uint256.Int, n)
	x := 1e12
	for i := range out {
		a, _ := new(big.Float).SetFloat64(x).Int(nil)
		out[i] = *uint256.MustFromBig(a)
		x *= factor
	}
	return out
}

func benchmarkSim(b *testing.B, sim *PoolSimulator, tokenIn, tokenOut string, amounts []uint256.Int, multi bool) {
	param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: tokenIn}, TokenOut: tokenOut}
	b.ReportAllocs()
	for b.Loop() {
		if multi {
			_, _ = sim.CalcAmtOuts(param, amounts)
			continue
		}
		for _, a := range amounts {
			param.TokenAmountIn.Amount = a
			_, _ = sim.CalcAmtOut(param)
		}
	}
}

// BenchmarkCalcAmtOuts140 quotes 140 ascending inputs one by one and with CalcAmtOuts, on a narrow grid (×1.08 a
// step, 1e12 to 4e16) and a wide one (×1.3, 1e12 to 7e27, past what the pools hold).
func BenchmarkCalcAmtOuts140(b *testing.B) {
	t := &testing.T{}
	big1e30 := "1000000000000000000000000000000"
	sims := []struct {
		name string
		sim  *PoolSimulator
	}{
		{"mainnet", simV2},
		{"deep", simOf(t, deepFullRangePool(b), [2]string{big1e30, big1e30}, nil)},
		{"gap", simOf(t, gapPool(b), [2]string{big1e30, big1e30}, nil)},
		{"dust", simOf(t, avaxDustPool(t), [2]string{big1e30, big1e30}, nil)},
	}
	for _, grid := range []struct {
		name   string
		factor float64
	}{{"narrow", 1.08}, {"wide", 1.3}} {
		amounts := benchInputs(140, grid.factor)
		for _, s := range sims {
			t0, t1 := s.sim.Info.Tokens[0], s.sim.Info.Tokens[1]
			for _, dir := range [][2]string{{t0, t1}, {t1, t0}} {
				name := grid.name + "/" + s.name + "/zeroForOne=" + fmt.Sprint(dir[0] == t0)
				b.Run(name+"/one-by-one", func(b *testing.B) { benchmarkSim(b, s.sim, dir[0], dir[1], amounts, false) })
				b.Run(name+"/multi", func(b *testing.B) { benchmarkSim(b, s.sim, dir[0], dir[1], amounts, true) })
			}
		}
	}
}
