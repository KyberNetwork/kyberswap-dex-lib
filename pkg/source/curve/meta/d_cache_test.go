package meta

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"math/rand/v2"
	"sync"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/plain"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/curve/base"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const dCacheBaseAddr = "0xbebc44782c7db0a1a60cb6fe97d0b483032ff1c7"

// dCachePairs are the pairs the meta pool serves (exchange and exchange_underlying, both ways), and two it refuses.
var dCachePairs = [][2]string{{"Am", "Bm"}, {"Bm", "Am"}, {"Am", "A"}, {"Am", "B"}, {"Am", "C"}, {"A", "Am"},
	{"B", "Am"}, {"C", "Am"}, {"Bm", "A"}, {"A", "B"}}

// newDCachePools builds the meta pool of TestCalcAmountOut on a source/curve/base or a curve/plain base pool, with
// the meta reserves scaled by scale/1000 so that random states differ.
func newDCachePools(t testing.TB, plainBase bool, scale int64) *PoolSimulator {
	t.Helper()
	var basePool pool.IPoolSimulator
	var err error
	if plainBase {
		basePool, err = plain.NewPoolSimulator(entity.Pool{
			Exchange: "curve-stable-plain", Type: "curve-stable-plain",
			Reserves: entity.PoolReserves{"93649867132724477811796755", "92440712316473", "175421309630243",
				"352290453972395231054279357"},
			Tokens: []*entity.PoolToken{{Address: "A", Decimals: 18}, {Address: "B", Decimals: 6},
				{Address: "C", Decimals: 6}},
			Extra:       `{"InitialA":"200000","FutureA":"200000","InitialATime":0,"FutureATime":0,"SwapFee":"1000000","AdminFee":"5000000000"}`,
			StaticExtra: `{"APrecision":"100","LpToken":"LPBase"}`,
		})
	} else {
		basePool, err = base.NewPoolSimulator(entity.Pool{
			Reserves: entity.PoolReserves{"93649867132724477811796755", "92440712316473", "175421309630243",
				"352290453972395231054279357"},
			Tokens: []*entity.PoolToken{{Address: "A"}, {Address: "B"}, {Address: "C"}},
			Extra:  `{"initialA":"5000","futureA":"2000","initialATime":1653559305,"futureATime":1654158027,"swapFee":"1000000","adminFee":"5000000000"}`,
			StaticExtra: `{"lpToken":"LPBase","aPrecision":"1","precisionMultipliers":["1","1000000000000","1000000000000"],` +
				`"rates":["1000000000000000000","1000000000000000000000000000000","1000000000000000000000000000000"]}`,
		})
	}
	require.NoError(t, err)
	r0 := new(big.Int).Mul(big.NewInt(4763102571534863), big.NewInt(scale))
	r1 := new(big.Int).Mul(big.NewInt(15272752439110), big.NewInt(scale))
	p, err := NewPoolSimulator(entity.Pool{
		Exchange: "curve", Type: "curve-meta",
		Reserves: entity.PoolReserves{r0.String() + "000000", r1.String() + "000000", "0"},
		Tokens:   []*entity.PoolToken{{Address: "Am"}, {Address: "Bm"}},
		Extra:    `{"initialA":"10000","futureA":"25000","initialATime":1649327847,"futureATime":1649925962,"swapFee":"4000000","adminFee":"5000000000"}`,
		StaticExtra: `{"lpToken":"LPMeta","basePool":"` + dCacheBaseAddr + `","rateMultiplier":"1000000000000000000",` +
			`"aPrecision":"100","underlyingTokens":["0x1","0x2","0x3","0x4"],"precisionMultipliers":["1","1"],"rates":["",""]}`,
	}, map[string]pool.IPoolSimulator{dCacheBaseAddr: basePool})
	require.NoError(t, err)
	return p
}

// uncached is a copy of p (with its own base pool) that solves for D on every quote, as before the cache.
func uncached(p *PoolSimulator) *PoolSimulator {
	c := p.CloneState().(*PoolSimulator)
	c.dCache.ok = false
	return c
}

func outcome(res *pool.CalcAmountOutResult, err error) string {
	if err != nil {
		return "err:" + err.Error()
	}
	return fmt.Sprintf("%s %s %s %s %d", res.TokenAmountOut.Token, res.TokenAmountOut.Amount, res.Fee.Token,
		res.Fee.Amount, res.Gas)
}

// quoteAll quotes every pair of dCachePairs at random amounts.
func quoteAll(p *PoolSimulator, rng *rand.Rand) []string {
	var out []string
	for range 2 {
		for _, pair := range dCachePairs {
			in, to := pair[0], pair[1]
			amount := new(big.Int).Lsh(big.NewInt(1+rng.Int64N(1_000_000)), uint(rng.IntN(55)))
			out = append(out, outcome(pool.CalcAmountOut(context.Background(), p,
				pool.TokenAmount{Token: in, Amount: amount}, to, nil)))
		}
	}
	return out
}

// swap applies one random swap to p: exchange or exchange_underlying, through UpdateBalance.
func swap(p *PoolSimulator, rng *rand.Rand) {
	pair := dCachePairs[rng.IntN(len(dCachePairs))]
	in, to := pair[0], pair[1]
	amount := new(big.Int).Lsh(big.NewInt(1+rng.Int64N(1_000_000)), uint(10+rng.IntN(50)))
	res, err := pool.CalcAmountOut(context.Background(), p, pool.TokenAmount{Token: in, Amount: amount}, to, nil)
	if err != nil {
		return
	}
	p.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: in, Amount: amount},
		TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
}

// Every quote with the cache equals the quote without it, bit for bit (amount, fee and error), across random
// states, swaps of both kinds and clones, on both base pool kinds.
func TestDCacheGoldenMatchesUncached(t *testing.T) {
	t.Parallel()
	for _, plainBase := range []bool{false, true} {
		rng := rand.New(rand.NewPCG(1, 2))
		var outs, errs int
		for s := range 30 {
			p := newDCachePools(t, plainBase, 1+rng.Int64N(3000))
			ref := uncached(p)
			for step := range 8 {
				seed := rng.Uint64()
				want := quoteAll(ref, rand.New(rand.NewPCG(seed, 0)))
				require.Equal(t, want, quoteAll(p, rand.New(rand.NewPCG(seed, 0))), "base plain %v state %d step %d",
					plainBase, s, step)
				for _, w := range want {
					outs++
					if w[:4] == "err:" {
						errs++
					}
				}
				if step%2 == 1 {
					p, ref = p.CloneState().(*PoolSimulator), ref.CloneState().(*PoolSimulator)
				}
				seed = rng.Uint64()
				swap(p, rand.New(rand.NewPCG(seed, 1)))
				swap(ref, rand.New(rand.NewPCG(seed, 1)))
				ref.dCache.ok = false
				require.Equal(t, ref.Info.Reserves, p.Info.Reserves)
			}
		}
		t.Logf("base plain %v: outputs %d, errors %d", plainBase, outs, errs)
		require.Less(t, errs*3, outs, "most quotes must succeed for the comparison to mean anything")
	}
}

func requireWarm(t *testing.T, p *PoolSimulator, what string) {
	t.Helper()
	require.True(t, p.dCache.ok, "%s: cold cache", what)
	bVPrice, _, err := p.basePool.GetVirtualPrice()
	require.NoError(t, err)
	xp, _ := p._xp_mem(p.Reserves, uint256.MustFromBig(bVPrice))
	want, err := p._get_D(xp, p._A())
	require.NoError(t, err)
	got, err := p.currentD(xp, p._A())
	require.NoError(t, err)
	require.Equal(t, want, got, what)
	require.Same(t, &p.dCache.d, got, "%s: not served from the cache", what)
}

// The cache is solved at construction and after every swap (both kinds) and base pool change, so it stays warm.
func TestDCacheWarmAfterEveryWriter(t *testing.T) {
	t.Parallel()
	p := newDCachePools(t, true, 1000)
	requireWarm(t, p, "NewPoolSimulator")
	for _, pair := range [][2]string{{"Am", "Bm"}, {"Bm", "Am"}, {"Am", "B"}, {"C", "Am"}, {"A", "Am"}} {
		c := p.CloneState().(*PoolSimulator)
		amount := big.NewInt(1e18)
		res, err := c.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: pair[0],
			Amount: amount}, TokenOut: pair[1]})
		require.NoError(t, err)
		c.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: pool.TokenAmount{Token: pair[0], Amount: amount},
			TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee})
		requireWarm(t, c, pair[0]+"→"+pair[1])
	}
	c := p.CloneState().(*PoolSimulator)
	other := newDCachePools(t, true, 1000)
	other.basePool.(*plain.PoolSimulator).UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: "A", Amount: new(big.Int).Exp(big.NewInt(10), big.NewInt(24), nil)},
		TokenAmountOut: pool.TokenAmount{Token: "B", Amount: big.NewInt(1e11)}, Fee: pool.TokenAmount{Amount: big.NewInt(0)}})
	c.SetBasePool(other.basePool)
	requireWarm(t, c, "SetBasePool")
}

// Quotes must take D from the cache: a planted D and a planted error show through.
func TestDCacheIsUsed(t *testing.T) {
	t.Parallel()
	p := newDCachePools(t, false, 1000)
	in := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "Am", Amount: big.NewInt(1e18)},
		TokenOut: "Bm"}
	want, err := p.CalcAmountOut(in)
	require.NoError(t, err)
	p.dCache.d.Sub(&p.dCache.d, new(uint256.Int).Div(&p.dCache.d, uint256.NewInt(1000)))
	got, err := p.CalcAmountOut(in)
	require.NoError(t, err)
	require.NotEqual(t, want.TokenAmountOut.Amount, got.TokenAmountOut.Amount)

	planted := errors.New("planted")
	p.dCache.err = planted
	_, err = p.CalcAmountOut(in)
	require.ErrorIs(t, err, planted)
}

// The base pool is shared and changes without the meta pool knowing (its virtual price moves), and the meta
// reserves can be written directly: the old D must then not be served.
func TestDCacheIgnoredAfterStateChangeWithoutWriter(t *testing.T) {
	t.Parallel()
	p := newDCachePools(t, true, 1000)
	p.basePool.(*plain.PoolSimulator).UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: "A", Amount: new(big.Int).Exp(big.NewInt(10), big.NewInt(24), nil)},
		TokenAmountOut: pool.TokenAmount{Token: "B", Amount: big.NewInt(1e11)}, Fee: pool.TokenAmount{Amount: big.NewInt(0)}})
	require.Equal(t, quoteAll(uncached(p), rand.New(rand.NewPCG(1, 1))), quoteAll(p, rand.New(rand.NewPCG(1, 1))))

	q := newDCachePools(t, false, 1000)
	q.Reserves[0] = new(uint256.Int).Mul(q.Reserves[0], uint256.NewInt(2))
	q.Info.Reserves[0] = q.Reserves[0].ToBig()
	require.Equal(t, quoteAll(uncached(q), rand.New(rand.NewPCG(2, 2))), quoteAll(q, rand.New(rand.NewPCG(2, 2))))
}

// While A ramps nothing is cached, and a D cached at the final A is not served while the clock is inside the ramp.
func TestDCacheNotUsedWhileARamps(t *testing.T) {
	t.Parallel()
	p := newDCachePools(t, false, 1000)
	inside := p.InitialATime + (p.FutureATime-p.InitialATime)/2
	p.now = func() int64 { return inside }
	p.cacheD()
	require.False(t, p.dCache.ok)
	p.now = nil
	p.cacheD()
	require.True(t, p.dCache.ok)
	p.now = func() int64 { return inside }
	ref := uncached(p)
	require.Equal(t, quoteAll(ref, rand.New(rand.NewPCG(3, 3))), quoteAll(p, rand.New(rand.NewPCG(3, 3))))
}

// A D that fails to solve is cached as its error, and quotes fail as before.
func TestDCacheKeepsDFailure(t *testing.T) {
	t.Parallel()
	p := newDCachePools(t, false, 1000)
	p.Reserves[0] = new(uint256.Int)
	p.Info.Reserves[0] = new(big.Int)
	p.cacheD()
	require.True(t, p.dCache.ok)
	require.ErrorIs(t, p.dCache.err, ErrDenominatorZero)
	require.Equal(t, quoteAll(uncached(p), rand.New(rand.NewPCG(4, 4))), quoteAll(p, rand.New(rand.NewPCG(4, 4))))
}

// Quotes only read the cache; concurrent quotes on one simulator and swaps on its clones race on nothing (-race).
func TestDCacheConcurrent(t *testing.T) {
	t.Parallel()
	p := newDCachePools(t, true, 1000)
	before := p.dCache
	want := quoteAll(uncached(p), rand.New(rand.NewPCG(5, 5)))
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for k := range 10 {
				assert.Equal(t, want, quoteAll(p, rand.New(rand.NewPCG(5, 5))))
				c, cr := p.CloneState().(*PoolSimulator), uncached(p)
				swap(c, rand.New(rand.NewPCG(uint64(g), uint64(k))))
				swap(cr, rand.New(rand.NewPCG(uint64(g), uint64(k))))
				cr.dCache.ok = false
				assert.Equal(t, quoteAll(cr, rand.New(rand.NewPCG(6, 6))), quoteAll(c, rand.New(rand.NewPCG(6, 6))))
			}
		})
	}
	wg.Wait()
	require.Equal(t, before, p.dCache)
}

func BenchmarkCalcAmountOutDCache(b *testing.B) {
	p := newDCachePools(b, true, 1000)
	for _, pair := range [][2]string{{"Am", "Bm"}, {"Am", "B"}} {
		in := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: pair[0], Amount: big.NewInt(1e18)},
			TokenOut: pair[1]}
		for _, c := range []struct {
			name string
			sim  *PoolSimulator
		}{{"cached", p}, {"uncached", uncached(p)}} {
			b.Run(pair[0]+"-"+pair[1]+"/"+c.name, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := c.sim.CalcAmountOut(in); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// currentD serves only its exact key: another xp (length or value) or another A solves again.
func TestDCacheKey(t *testing.T) {
	t.Parallel()
	p := newDCachePools(t, false, 1000)
	bVPrice, _, err := p.basePool.GetVirtualPrice()
	require.NoError(t, err)
	xp, _ := p._xp_mem(p.Reserves, uint256.MustFromBig(bVPrice))
	a := p._A()
	got, err := p.currentD(xp, a)
	require.NoError(t, err)
	require.Same(t, &p.dCache.d, got)
	other := []*uint256.Int{xp[0], new(uint256.Int).AddUint64(xp[1], 1)}
	for name, tc := range map[string]struct {
		xp []*uint256.Int
		a  *uint256.Int
	}{
		"shorter xp": {xp[:1], a},
		"other xp":   {other, a},
		"other A":    {xp, new(uint256.Int).AddUint64(a, 1)},
	} {
		want, wantErr := p._get_D(tc.xp, tc.a)
		got, gotErr := p.currentD(tc.xp, tc.a)
		require.Equal(t, wantErr, gotErr, name)
		require.Equal(t, want, got, name)
		require.NotSame(t, &p.dCache.d, got, name)
	}
}

// panickingBase is a base pool whose virtual price panics, as a degenerate base state can.
type panickingBase struct{ ICurveBasePool }

func (panickingBase) GetVirtualPrice() (*big.Int, *big.Int, error) { panic("degenerate base pool") }

// Solving eagerly must not panic where nothing panicked before (construction, SetBasePool): nothing is cached.
func TestDCacheNotCachedWhenBasePanics(t *testing.T) {
	t.Parallel()
	p := newDCachePools(t, false, 1000)
	require.NotPanics(t, func() { p.SetBasePool(panickingBase{p.basePool}) })
	require.False(t, p.dCache.ok)
}
