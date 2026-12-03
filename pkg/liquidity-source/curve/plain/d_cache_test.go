package plain

import (
	"errors"
	"fmt"
	"math/big"
	"math/rand"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// memoState describes one random plain pool state for the D cache tests.
type memoState struct {
	decimals   []uint8
	reserves   []string // token reserves then LP supply
	a, aPrec   string
	futureA    string
	futureTime int64
	fee        string
}

func randMemoState(r *rand.Rand) memoState {
	n := 2 + r.Intn(3)
	decs := []uint8{6, 8, 18}
	s := memoState{aPrec: []string{"1", "100"}[r.Intn(2)], fee: fmt.Sprint(1000000 + r.Intn(4000000))}
	total := new(big.Int)
	for i := 0; i < n; i++ {
		d := decs[r.Intn(len(decs))]
		s.decimals = append(s.decimals, d)
		units := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(d)), nil)
		amt := new(big.Int).Mul(big.NewInt(1+r.Int63n(1_000_000_000)), units)
		s.reserves = append(s.reserves, amt.String())
		total.Add(total, new(big.Int).Mul(amt, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(18-d)), nil)))
	}
	s.reserves = append(s.reserves, total.String())
	aBase := 1 + r.Intn(5000)
	if s.aPrec == "100" {
		aBase *= 100
	}
	s.a = fmt.Sprint(aBase)
	s.futureA = s.a
	if r.Intn(3) == 0 { // a ramp still running: nothing is cached; a ramp of 1 over ~127 years keeps A fixed in a run
		s.futureA = fmt.Sprint(aBase + 1)
		s.futureTime = 4_000_000_000
	}
	return s
}

func newMemoPool(t testing.TB, s memoState) *PoolSimulator {
	t.Helper()
	tokens := make([]*entity.PoolToken, len(s.decimals))
	for i, d := range s.decimals {
		tokens[i] = &entity.PoolToken{Address: fmt.Sprintf("0x%040x", i+1), Decimals: d, Swappable: true}
	}
	extra := fmt.Sprintf(`{"InitialA":%q,"FutureA":%q,"InitialATime":1,"FutureATime":%d,"SwapFee":%q,"AdminFee":"5000000000"}`,
		s.a, s.futureA, s.futureTime, s.fee)
	static := fmt.Sprintf(`{"APrecision":%q,"LpToken":"0x00000000000000000000000000000000000000ff"}`, s.aPrec)
	ep := entity.Pool{Address: "0x00000000000000000000000000000000000000aa", Exchange: "curve-stable-plain",
		Type: "curve-stable-plain", Reserves: s.reserves, Tokens: tokens, Extra: extra, StaticExtra: static}
	p, err := NewPoolSimulator(ep)
	require.NoError(t, err)
	return p
}

// memoTwins returns the same state twice: with the D cache, and with it switched off (the old code path).
func memoTwins(t testing.TB, s memoState) (*PoolSimulator, *PoolSimulator) {
	cached, ref := newMemoPool(t, s), newMemoPool(t, s)
	ref.dCache.ok = false
	return cached, ref
}

// uncached is a copy of p that solves for D on every quote, as before the cache.
func uncached(p *PoolSimulator) *PoolSimulator {
	c := p.CloneState().(*PoolSimulator)
	c.dCache.ok = false
	return c
}

func outcome(v any, err error) string {
	if err != nil {
		return "err:" + err.Error()
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// quoteAll runs every quote that reads the current-state D and returns each output as text.
func quoteAll(r *rand.Rand, p *PoolSimulator) []string {
	n := p.numTokens
	var out []string
	vp, d, err := p.GetVirtualPrice()
	out = append(out, outcome([]*big.Int{vp, d}, err))
	for k := 0; k < 3; k++ {
		i, j := r.Intn(n), r.Intn(n)
		if i == j {
			j = (i + 1) % n
		}
		amt := new(big.Int).Div(p.Info.Reserves[i], big.NewInt(1+r.Int63n(10000)))
		res, err := p.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: p.Info.Tokens[i], Amount: amt}, TokenOut: p.Info.Tokens[j]})
		if err == nil {
			out = append(out, outcome([]any{res.TokenAmountOut, res.Fee, res.Gas}, nil))
		} else {
			out = append(out, outcome(nil, err))
		}
		amounts := make([]*big.Int, n)
		for x := range amounts {
			amounts[x] = new(big.Int).Div(p.Info.Reserves[x], big.NewInt(1+r.Int63n(1000)))
		}
		in, err := p.CalcAmountIn(pool.CalcAmountInParams{
			TokenAmountOut: pool.TokenAmount{Token: p.Info.Tokens[j], Amount: new(big.Int).Div(amt, big.NewInt(3))},
			TokenIn:        p.Info.Tokens[i]})
		if err == nil {
			out = append(out, outcome([]any{in.TokenAmountIn, in.Fee, in.Gas}, nil))
		} else {
			out = append(out, outcome(nil, err))
		}
		mint, err := p.CalculateTokenAmount(amounts, k%2 == 0)
		out = append(out, outcome(mint, err))
		added, err := p.CloneState().(*PoolSimulator).AddLiquidity(amounts)
		out = append(out, outcome(added, err))
		lp := new(big.Int).Div(p.LpSupply.ToBig(), big.NewInt(1+r.Int63n(1000)))
		dy, fee, err := p.CalculateWithdrawOneCoin(lp, i)
		out = append(out, outcome([]*big.Int{dy, fee}, err))
	}
	return out
}

// mutate applies one random state change to both twins: a swap, a deposit or a one-coin withdrawal, through each
// writer. The reference twin stays uncached.
func mutate(t testing.TB, r *rand.Rand, a, b *PoolSimulator) {
	n := a.numTokens
	i := r.Intn(n)
	j := (i + 1 + r.Intn(n-1)) % n
	amt := new(big.Int).Div(a.Info.Reserves[i], big.NewInt(1+r.Int63n(100)))
	lp := new(uint256.Int).Div(&a.LpSupply, uint256.NewInt(uint64(2+r.Intn(1000))))
	amounts := make([]uint256.Int, n)
	for x := range amounts {
		amounts[x].Div(&a.reserves[x], uint256.NewInt(uint64(1+r.Intn(1000))))
	}
	op := r.Intn(5)
	for _, p := range []*PoolSimulator{a, b} {
		switch op {
		case 0:
			res, err := p.CalcAmountOut(pool.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: p.Info.Tokens[i], Amount: amt}, TokenOut: p.Info.Tokens[j]})
			if err != nil {
				return
			}
			p.UpdateBalance(pool.UpdateBalanceParams{
				TokenAmountIn:  pool.TokenAmount{Token: p.Info.Tokens[i], Amount: amt},
				TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
		case 1:
			if _, err := p.AddLiquidityU256(amounts); err != nil {
				return
			}
		case 2:
			if _, err := p.RemoveLiquidityOneCoinU256(lp, i); err != nil {
				return
			}
		case 3:
			var mint uint256.Int
			fees := make([]uint256.Int, n)
			if err := p.CalculateTokenAmountU256(amounts, true, &mint, fees); err != nil {
				return
			}
			require.NoError(t, p.ApplyAddLiquidity(amounts, fees, &mint))
		default:
			var dy, fee uint256.Int
			if err := p.CalculateWithdrawOneCoinU256(lp, i, &dy, &fee); err != nil {
				return
			}
			require.NoError(t, p.ApplyRemoveLiquidityOneCoinU256(i, lp, &dy, &fee))
		}
	}
	b.dCache.ok = false
}

// Every quote with the cache equals the quote without it, bit for bit (amount, fee and error), across random
// states, every writer and clones.
func TestDCacheGoldenMatchesUncached(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewSource(554))
	var outs, errs int
	defer func() {
		t.Logf("outputs %d, errors %d", outs, errs)
		require.Less(t, errs*4, outs, "most quotes must succeed for the comparison to mean anything")
	}()
	for s := range 300 {
		st := randMemoState(r)
		cached, ref := memoTwins(t, st)
		seed := r.Int63()
		for step := range 8 {
			rm, rr := rand.New(rand.NewSource(seed+int64(step))), rand.New(rand.NewSource(seed+int64(step)))
			want := quoteAll(rr, ref)
			require.Equal(t, want, quoteAll(rm, cached), "state %d step %d", s, step)
			for _, w := range want {
				outs++
				if len(w) > 4 && w[:4] == "err:" {
					errs++
				}
			}
			if step%2 == 1 {
				cached, ref = cached.CloneState().(*PoolSimulator), ref.CloneState().(*PoolSimulator)
			}
			mutate(t, rand.New(rand.NewSource(seed^int64(step))), cached, ref)
			require.Equal(t, ref.Info.Reserves, cached.Info.Reserves)
			require.Equal(t, ref.LpSupply, cached.LpSupply)
		}
	}
}

func requireWarm(t *testing.T, p *PoolSimulator, what string) {
	t.Helper()
	d, err := p.cachedD(xpMem(p.extra.RateMultipliers, p.reserves), p._A())
	require.NoError(t, err, what)
	require.NotNil(t, d, "%s: cold cache", what)
	var want uint256.Int
	require.NoError(t, p.getD(xpMem(p.extra.RateMultipliers, p.reserves), p._A(), &want))
	require.Equal(t, want, *d, what)
}

// The cache is solved at construction and again by every writer, so it stays warm: a cold cache is correct but
// slow, which is what the cache is for.
func TestDCacheWarmAfterEveryWriter(t *testing.T) {
	t.Parallel()
	p := newClonePool(t)
	requireWarm(t, p, "NewPoolSimulator")
	c := p.CloneState().(*PoolSimulator)
	amountIn := pool.TokenAmount{Token: c.Info.Tokens[0], Amount: big.NewInt(1e18)}
	res, err := c.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: amountIn, TokenOut: c.Info.Tokens[2]})
	require.NoError(t, err)
	c.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: amountIn, TokenAmountOut: *res.TokenAmountOut,
		Fee: *res.Fee})
	requireWarm(t, c, "UpdateBalance")
	for _, name := range []string{"AddLiquidityU256", "ApplyAddLiquidity",
		"RemoveLiquidityOneCoinU256", "ApplyRemoveLiquidityOneCoinU256"} {
		c := p.CloneState().(*PoolSimulator)
		cloneBaseOps[name](t, c)
		requireWarm(t, c, name)
	}
	requireWarm(t, p, "original after its clones' writes")
}

// Quotes must take D, or the error solving for it, from the cache: that is the whole saving, and an unused cache
// would still pass every equivalence test. A planted D and a planted error show through every reader.
func TestDCacheIsUsed(t *testing.T) {
	t.Parallel()
	p := newClonePool(t)
	in := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: p.Info.Tokens[0],
		Amount: big.NewInt(1e18)}, TokenOut: p.Info.Tokens[1]}
	lp := big.NewInt(1e18)
	amounts := []*big.Int{big.NewInt(1e18), big.NewInt(1e6), big.NewInt(1e6)}
	wantOut, err := p.CalcAmountOut(in)
	require.NoError(t, err)
	wantVP, _, err := p.GetVirtualPrice()
	require.NoError(t, err)
	wantDy, _, err := p.CalculateWithdrawOneCoin(lp, 1)
	require.NoError(t, err)
	wantMint, err := p.CalculateTokenAmount(amounts, true)
	require.NoError(t, err)
	wantAdd, err := p.CloneState().(*PoolSimulator).AddLiquidity(amounts)
	require.NoError(t, err)

	p.dCache.d.Sub(&p.dCache.d, new(uint256.Int).Div(&p.dCache.d, uint256.NewInt(10_000)))
	gotOut, err := p.CalcAmountOut(in)
	require.NoError(t, err)
	require.NotEqual(t, wantOut.TokenAmountOut.Amount, gotOut.TokenAmountOut.Amount)
	gotVP, _, err := p.GetVirtualPrice()
	require.NoError(t, err)
	require.NotEqual(t, wantVP, gotVP)
	gotDy, _, err := p.CalculateWithdrawOneCoin(lp, 1)
	require.NoError(t, err)
	require.NotEqual(t, wantDy, gotDy)
	gotMint, err := p.CalculateTokenAmount(amounts, true)
	require.NoError(t, err)
	require.NotEqual(t, wantMint, gotMint)
	gotAdd, err := p.CloneState().(*PoolSimulator).AddLiquidity(amounts)
	require.NoError(t, err)
	require.NotEqual(t, wantAdd, gotAdd)

	planted := errors.New("planted")
	p.dCache.err = planted
	_, err = p.CalcAmountOut(in)
	require.ErrorIs(t, err, planted)
	_, err = p.CalcAmountIn(pool.CalcAmountInParams{TokenAmountOut: *wantOut.TokenAmountOut, TokenIn: p.Info.Tokens[0]})
	require.ErrorIs(t, err, planted)
	_, _, err = p.GetVirtualPrice()
	require.ErrorIs(t, err, planted)
}

// A pool whose D cannot be solved (a zero balance) caches the failure and fails every quote as before, including
// the checks getY makes before solving for D.
func TestDCacheKeepsDFailure(t *testing.T) {
	t.Parallel()
	st := randMemoState(rand.New(rand.NewSource(3)))
	st.futureTime = 0
	st.reserves[0] = "0"
	p := newMemoPool(t, st)
	require.True(t, p.dCache.ok)
	require.ErrorIs(t, p.dCache.err, ErrZero)
	ref := uncached(p)
	for k := range 5 {
		require.Equal(t, quoteAll(rand.New(rand.NewSource(int64(k))), ref),
			quoteAll(rand.New(rand.NewSource(int64(k))), p))
	}
	for _, token := range p.Info.Tokens { // same token in and out: ErrTokenFromEqualsTokenTo, not D's error
		in := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: token, Amount: big.NewInt(1e6)},
			TokenOut: token}
		_, gotErr := p.CalcAmountOut(in)
		_, wantErr := ref.CalcAmountOut(in)
		require.ErrorIs(t, gotErr, ErrTokenFromEqualsTokenTo)
		require.Equal(t, wantErr.Error(), gotErr.Error())
	}
}

// Meta pools write their base pool's reserves directly, without a writer: the D of the old reserves must then not
// be served.
func TestDCacheIgnoredAfterDirectReserveWrite(t *testing.T) {
	t.Parallel()
	p := newClonePool(t)
	p.reserves[1].Add(&p.reserves[1], p.reserves[1].Clone())
	p.Info.Reserves[1] = p.reserves[1].ToBig()
	d, err := p.cachedD(xpMem(p.extra.RateMultipliers, p.reserves), p._A())
	require.Nil(t, d)
	require.NoError(t, err)
	for k := range 5 {
		require.Equal(t, quoteAll(rand.New(rand.NewSource(int64(k))), uncached(p)),
			quoteAll(rand.New(rand.NewSource(int64(k))), p))
	}
}

// While A ramps it changes with time: nothing is cached, and a D cached before the ramp started is not served.
func TestDCacheNotUsedWhileARamps(t *testing.T) {
	t.Parallel()
	const now = 1_800_000_000
	st := randMemoState(rand.New(rand.NewSource(5)))
	st.futureA = st.a + "0" // A ×10
	st.futureTime = now + 3600
	p := newMemoPool(t, st)
	p.now = func() int64 { return now }
	p.cacheD()
	require.False(t, p.dCache.ok)

	p.now = func() int64 { return now + 7200 } // ramp over: cached at the final A
	p.cacheD()
	require.True(t, p.dCache.ok)
	p.now = func() int64 { return now } // the clock back inside the ramp: the cache must not be served
	d, err := p.cachedD(xpMem(p.extra.RateMultipliers, p.reserves), p._A())
	require.Nil(t, d)
	require.NoError(t, err)
	ref := uncached(p)
	for k := range 5 {
		require.Equal(t, quoteAll(rand.New(rand.NewSource(int64(k))), ref),
			quoteAll(rand.New(rand.NewSource(int64(k))), p))
	}
}

// cachedD serves only its exact key: other xp (length or value), another amp, or a nil amp miss.
func TestDCacheKey(t *testing.T) {
	t.Parallel()
	p := newClonePool(t)
	xp := xpMem(p.extra.RateMultipliers, p.reserves)
	a := p._A()
	d, err := p.cachedD(xp, a)
	require.NoError(t, err)
	require.NotNil(t, d)
	other := slices.Clone(xp)
	other[2].AddUint64(&other[2], 1)
	for name, tc := range map[string]struct {
		xp  []uint256.Int
		amp *uint256.Int
	}{
		"shorter xp": {xp[:2], a},
		"other xp":   {other, a},
		"other amp":  {xp, new(uint256.Int).AddUint64(a, 1)},
		"nil amp":    {xp, nil},
		"empty":      {nil, a},
	} {
		d, err := p.cachedD(tc.xp, tc.amp)
		require.Nil(t, d, name)
		require.NoError(t, err, name)
	}
}

// Quotes only read: the cache is the same after any number of them, so concurrent quotes on one simulator are
// race-free.
func TestDCacheQuotesDoNotWrite(t *testing.T) {
	t.Parallel()
	p := newClonePool(t)
	before := p.dCache
	quoteAll(rand.New(rand.NewSource(1)), p)
	require.Equal(t, before, p.dCache)
}

// Concurrent quotes on one state and on clones that swap: race-free and equal to the uncached result (-race).
func TestDCacheConcurrent(t *testing.T) {
	t.Parallel()
	st := randMemoState(rand.New(rand.NewSource(1)))
	st.futureTime = 0
	cached, ref := memoTwins(t, st)
	want := quoteAll(rand.New(rand.NewSource(9)), ref)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for k := range 20 {
				assert.Equal(t, want, quoteAll(rand.New(rand.NewSource(9)), cached))
				c, cr := cached.CloneState().(*PoolSimulator), uncached(ref)
				mutate(t, rand.New(rand.NewSource(int64(g*100+k))), c, cr)
				assert.Equal(t, quoteAll(rand.New(rand.NewSource(int64(k))), cr),
					quoteAll(rand.New(rand.NewSource(int64(k))), c))
			}
		})
	}
	wg.Wait()
}

func FuzzDCacheMatchesUncached(f *testing.F) {
	for _, s := range []int64{1, 2, 3, 554, 1e9} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, seed int64) {
		r := rand.New(rand.NewSource(seed))
		cached, ref := memoTwins(t, randMemoState(r))
		for range 4 {
			s := r.Int63()
			require.Equal(t, quoteAll(rand.New(rand.NewSource(s)), ref), quoteAll(rand.New(rand.NewSource(s)), cached))
			mutate(t, rand.New(rand.NewSource(r.Int63())), cached, ref)
		}
	})
}

// BenchmarkDCache: reads repeated on one unchanged state, with and without the cache.
func BenchmarkDCache(b *testing.B) {
	lp := uint256.MustFromDecimal("1000000000000000000000")
	amounts := []uint256.Int{*uint256.NewInt(1_000_000), {}, {}}
	in := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "0x6b175474e89094c44da98b954eedeac495271d0f",
		Amount: big.NewInt(1e18)}, TokenOut: "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48"}
	ops := map[string]func(p *PoolSimulator){
		"VirtualPrice": func(p *PoolSimulator) {
			var vp, d uint256.Int
			_ = p.GetVirtualPriceU256(&vp, &d)
		},
		"WithdrawOneCoin": func(p *PoolSimulator) {
			var dy, fee uint256.Int
			_ = p.CalculateWithdrawOneCoinU256(lp, 1, &dy, &fee)
		},
		"TokenAmount": func(p *PoolSimulator) {
			var mint uint256.Int
			var fees [3]uint256.Int
			_ = p.CalculateTokenAmountU256(amounts, true, &mint, fees[:])
		},
		"CalcAmountOut": func(p *PoolSimulator) {
			_, _ = p.CalcAmountOut(in)
		},
	}
	for _, name := range []string{"VirtualPrice", "WithdrawOneCoin", "TokenAmount", "CalcAmountOut"} {
		for _, on := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/cache=%v", name, on), func(b *testing.B) {
				p := newClonePool(b)
				if !on {
					p.dCache.ok = false
				}
				b.ReportAllocs()
				for b.Loop() {
					ops[name](p)
				}
			})
		}
	}
}

// A state whose D overflows panics in getD. Solving it eagerly must not panic the constructor: nothing is cached,
// and quotes panic (or, through pool.CalcAmountOut, fail) as they did before.
func TestDCacheOverflowNotCached(t *testing.T) {
	t.Parallel()
	st := randMemoState(rand.New(rand.NewSource(8)))
	st.futureTime = 0
	for i := range st.decimals {
		st.decimals[i] = 18
		st.reserves[i] = "1" + strings.Repeat("0", 70)
	}
	p := newMemoPool(t, st)
	require.False(t, p.dCache.ok)
	var vp, d uint256.Int
	require.Panics(t, func() { _ = p.GetVirtualPriceU256(&vp, &d) })
}
