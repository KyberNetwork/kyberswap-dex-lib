package uniswapv3

import (
	"math/rand"
	"sort"
	"strconv"
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// randomLadderPool is a pool of a few positions at random ranges and sizes, some far apart and some
// thin, so swaps cross initialized ticks, empty words at zero and at nonzero liquidity, and the float
// walk over long runs of empty words.
func randomLadderPool(t testing.TB, rng *rand.Rand) *Pool {
	spacing := []int{1, 10, 50, 60, 100, 200}[rng.Intn(6)]
	fee := []FeeAmount{FeeLowest, FeeLow, FeeMedium, FeeHigh, 0, 50_000}[rng.Intn(6)]
	span := (MaxTick / spacing) - 1
	nets := map[int]*int256.Int{}
	type position struct {
		lo, hi int
		l      *uint256.Int
	}
	var positions []position
	for range 1 + rng.Intn(6) {
		width := 1 + rng.Intn([]int{3, 300, 30_000, span}[rng.Intn(4)])
		lo := rng.Intn(2*span) - span
		hi := min(lo+width, span)
		if hi <= lo {
			continue
		}
		l := randBelow(rng, new(uint256.Int).Exp(uint256.NewInt(10), uint256.NewInt(uint64(2+rng.Intn(24)))))
		l.AddUint64(l, 1)
		positions = append(positions, position{lo * spacing, hi * spacing, l})
		for _, e := range []struct {
			tick int
			sign int64
		}{{lo * spacing, 1}, {hi * spacing, -1}} {
			if nets[e.tick] == nil {
				nets[e.tick] = new(int256.Int)
			}
			nets[e.tick].Add(nets[e.tick], new(int256.Int).Mul((*int256.Int)(l), int256.NewInt(e.sign)))
		}
	}
	if len(positions) == 0 {
		return nil
	}
	var ticks []TickU256
	for idx, net := range nets {
		gross := new(int256.Int).Set(net) // its size is enough to mark it initialized
		if gross.IsNegative() {
			gross.Neg(gross)
		} else if gross.IsZero() {
			gross.SetOne()
		}
		ticks = append(ticks, TickU256{Index: idx, LiquidityGross: (*uint256.Int)(gross), LiquidityNet: net})
	}
	sort.Slice(ticks, func(i, j int) bool { return ticks[i].Index < ticks[j].Index })
	var cur int
	if rng.Intn(3) == 0 {
		cur = rng.Intn(2*MaxTick-2) - MaxTick + 1
	} else {
		p := positions[rng.Intn(len(positions))]
		cur = p.lo + rng.Intn(p.hi-p.lo)
	}
	liq := new(uint256.Int)
	for _, p := range positions {
		if p.lo <= cur && cur < p.hi {
			liq.Add(liq, p.l)
		}
	}
	var lo, hi uint256.Int
	require.NoError(t, GetSqrtRatioAtTick(cur, &lo))
	require.NoError(t, GetSqrtRatioAtTick(cur+1, &hi))
	var gap, off uint256.Int
	gap.Sub(&hi, &lo)
	if !gap.IsZero() {
		off.Mod(uint256.NewInt(rng.Uint64()), &gap)
	}
	lo.Add(&lo, &off)
	p, err := NewPool(fee, lo, *liq, cur, ticks, spacing)
	require.NoError(t, err)
	return p
}

// randBelow is a random uint256 in [0, n), n > 0.
func randBelow(rng *rand.Rand, n *uint256.Int) *uint256.Int {
	z := &uint256.Int{rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()}
	return z.Mod(z, n)
}

// A SwapCheckpoints quote is Swap's, field for field, in any order of amounts, on random pools; and the
// float walk's marks were met.
func TestSwapCheckpointsMatchSwap(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	var quotes, walkMarks, keptWords int
	for range testutil.Rounds(3000) {
		p := randomLadderPool(t, rng)
		if p == nil {
			continue
		}
		for _, zeroForOne := range []bool{true, false} {
			var limit uint256.Int
			if rng.Intn(4) == 0 { // a limit past the price
				var target uint256.Int
				tick := p.TickCurrent + (rng.Intn(20_000)+1)*map[bool]int{true: -1, false: 1}[zeroForOne]
				if GetSqrtRatioAtTick(max(min(tick, MaxTick), MinTick), &target) == nil {
					limit = target
				}
			}
			l := p.NewSwapCheckpoints(zeroForOne, limit)
			var amounts []uint256.Int
			for x := 1.0; x < 1e40; x *= 1.3 {
				amounts = append(amounts, *uint256.MustFromDecimal(strconv.FormatFloat(x, 'f', 0, 64)))
			}
			for range 100 {
				amounts = append(amounts, *randBelow(rng, new(uint256.Int).Lsh(uint256.NewInt(1), uint(1+rng.Intn(130)))))
			}
			rng.Shuffle(len(amounts), func(i, j int) { amounts[i], amounts[j] = amounts[j], amounts[i] })
			for _, a := range amounts {
				want, werr := p.Swap(zeroForOne, a, limit)
				got, gerr := l.Swap(a)
				require.Equal(t, werr, gerr, "amount %v", a.Dec())
				require.Equal(t, want, got, "amount %v", a.Dec())
				quotes++
			}
			// the edges of every mark: an input that ends at a mark, just before or after it, or at its safe bound
			var edges []uint256.Int
			for _, m := range l.marks {
				if !m.safeFrom.Eq(&m.cur.used) {
					walkMarks++
				}
				for _, base := range []uint256.Int{m.cur.used, m.safeFrom} {
					for _, d := range []int64{-2, -1, 0, 1, 2} {
						var a uint256.Int
						if d < 0 {
							if base.Lt(uint256.NewInt(uint64(-d))) {
								continue
							}
							a.SubUint64(&base, uint64(-d))
						} else {
							a.AddUint64(&base, uint64(d))
						}
						edges = append(edges, a)
					}
				}
			}
			for _, run := range l.runs {
				keptWords += len(run.pre)
			}
			fresh := p.NewSwapCheckpoints(zeroForOne, limit)
			for _, a := range edges {
				if a.BitLen() > 199 {
					continue
				}
				want, werr := p.Swap(zeroForOne, a, limit)
				for _, lad := range []*SwapCheckpoints{l, fresh} {
					got, gerr := lad.Swap(a)
					require.Equal(t, werr, gerr, "edge amount %v", a.Dec())
					require.Equal(t, want, got, "edge amount %v", a.Dec())
					quotes++
				}
			}
		}
	}
	t.Logf("%d quotes, %d float-walk marks, %d words kept", quotes, walkMarks, keptWords)
	require.Positive(t, walkMarks)
	require.Positive(t, keptWords)
}

// Quotes that end inside one long run of empty words read its kept words: each is Swap's, in any order.
func TestSwapCheckpointsKeptWordsMatchSwap(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	var kept int
	for _, spacing := range []int{1, 10, 60, 200} {
		for _, liquidity := range []string{"6694992424", "123456789012345678901", "1000"} {
			p, err := NewPool(FeeMedium, *uint256.MustFromDecimal("79228162514264337593543950336"),
				*uint256.MustFromDecimal(liquidity), 0, fullRangeTicks(spacing, liquidity), spacing)
			require.NoError(t, err)
			for _, zeroForOne := range []bool{true, false} {
				l := p.NewSwapCheckpoints(zeroForOne, uint256.Int{})
				var amounts []uint256.Int
				for range 400 {
					amounts = append(amounts, *randBelow(rng, new(uint256.Int).Lsh(uint256.NewInt(1), uint(1+rng.Intn(100)))))
				}
				for _, a := range amounts {
					want, werr := p.Swap(zeroForOne, a, uint256.Int{})
					got, gerr := l.Swap(a)
					require.Equal(t, werr, gerr, "amount %v", a.Dec())
					require.Equal(t, want, got, "amount %v", a.Dec())
				}
				for _, run := range l.runs {
					kept += len(run.pre)
				}
			}
		}
	}
	t.Logf("%d words kept", kept)
	require.Positive(t, kept)
}

// An input of 2^255 or more is negative to Swap, which takes it for an exact output. The checkpoints give the same
// result and do not walk for it: with input to spare past every mark, that walk takes minutes.
func TestSwapCheckpointsMatchSwapOnNegativeInputs(t *testing.T) {
	rng := rand.New(rand.NewSource(13))
	var negative []uint256.Int
	for _, a := range []*uint256.Int{
		new(uint256.Int).Lsh(uint256.NewInt(1), 255),
		new(uint256.Int).AddUint64(new(uint256.Int).Lsh(uint256.NewInt(1), 255), 1),
		new(uint256.Int).Neg(uint256.NewInt(1e18)),
		new(uint256.Int).Neg(uint256.NewInt(1)),
	} {
		negative = append(negative, *a)
	}
	for range testutil.Rounds(300) {
		p := randomLadderPool(t, rng)
		if p == nil {
			continue
		}
		for _, zeroForOne := range []bool{true, false} {
			for _, limit := range []uint256.Int{{}, p.SqrtRatioX96} { // the second is refused
				l := p.NewSwapCheckpoints(zeroForOne, limit)
				for _, a := range append(negative, *uint256.NewInt(1000)) { // the last: a quote after them is Swap's too
					want, werr := p.Swap(zeroForOne, a, limit)
					got, gerr := l.Swap(a)
					require.Equal(t, werr, gerr, "amount %v", a.Hex())
					require.Equal(t, want, got, "amount %v", a.Hex())
				}
			}
		}
	}
}

// The amount-out quoter is registered for the uniswap-v3 simulator itself, not for a type that embeds it.
func TestOutQuoterIsRegisteredForTheV3SimulatorOnly(t *testing.T) {
	type wrapped struct{ *PoolSimulator }
	sim := &PoolSimulator{V3Pool: &Pool{}}
	sim.Info.Tokens = []string{"a", "b"}
	require.NotNil(t, pool.NewAmtOutQuoter(sim, "a", "b"))
	require.Nil(t, pool.NewAmtOutQuoter(sim, "a", "c"))
	require.Nil(t, pool.NewAmtOutQuoter(wrapped{sim}, "a", "b"))
}

// The amount-out quoter's CalcAmtOut is the simulator's, result and error, in either direction, on random pools
// with reserves that some quotes exceed.
func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	var quotes int
	for range testutil.Rounds(400) {
		p := randomLadderPool(t, rng)
		if p == nil {
			continue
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
		for _, dir := range [][2]string{{"a", "b"}, {"b", "a"}} {
			q := pool.NewAmtOutQuoter(sim, dir[0], dir[1])
			require.NotNil(t, q)
			for range 60 {
				in, out := dir[0], dir[1]
				if rng.Intn(8) == 0 { // the other direction, on the same quoter
					in, out = out, in
				}
				params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in,
					Amount: *randBelow(rng, new(uint256.Int).Lsh(uint256.NewInt(1), uint(1+rng.Intn(130))))},
					TokenOut: out}
				want, werr := sim.CalcAmtOut(params)
				got, gerr := q.CalcAmtOut(params)
				require.Equal(t, werr, gerr)
				require.Equal(t, want, got)
				quotes++
			}
		}
	}
	t.Logf("%d quotes", quotes)
}
