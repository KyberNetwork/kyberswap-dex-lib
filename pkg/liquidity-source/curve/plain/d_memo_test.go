package plain

import (
	"fmt"
	"math/big"
	"math/rand"
	"sync"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// memoState describes one random plain pool state for the memo tests.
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
	if r.Intn(3) == 0 { // a ramp still running: _A reads the clock; a ramp of 1 over ~127 years keeps A fixed in a run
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

// memoTwins returns the same state twice: with the memo, and with it switched off (the old code path).
func memoTwins(t testing.TB, s memoState) (*PoolSimulator, *PoolSimulator) {
	memo, plain := newMemoPool(t, s), newMemoPool(t, s)
	plain.dMemo = nil
	return memo, plain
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
		mint, err := p.CalculateTokenAmount(amounts, k%2 == 0)
		out = append(out, outcome(mint, err))
		lp := new(big.Int).Div(p.LpSupply.ToBig(), big.NewInt(1+r.Int63n(1000)))
		dy, fee, err := p.CalculateWithdrawOneCoin(lp, i)
		out = append(out, outcome([]*big.Int{dy, fee}, err))
	}
	return out
}

// mutate applies one random state-changing operation to both twins.
func mutate(t testing.TB, r *rand.Rand, a, b *PoolSimulator) {
	n := a.numTokens
	i := r.Intn(n)
	j := (i + 1 + r.Intn(n-1)) % n
	amt := new(big.Int).Div(a.Info.Reserves[i], big.NewInt(1+r.Int63n(100)))
	for _, p := range []*PoolSimulator{a, b} {
		res, err := p.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: p.Info.Tokens[i], Amount: amt}, TokenOut: p.Info.Tokens[j]})
		if err != nil {
			return
		}
		p.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: p.Info.Tokens[i], Amount: amt},
			TokenAmountOut: *res.TokenAmountOut, Fee: *res.Fee, SwapInfo: res.SwapInfo})
	}
}

// Every quote with the memo equals the quote without it, bit for bit, across random states, swaps and clones.
func TestDMemoGoldenMatchesUnmemoized(t *testing.T) {
	r := rand.New(rand.NewSource(554))
	var outs, errs int
	defer func() {
		t.Logf("outputs %d, errors %d", outs, errs)
		require.Less(t, errs*4, outs, "most quotes must succeed for the comparison to mean anything")
	}()
	for s := 0; s < 300; s++ {
		st := randMemoState(r)
		memo, ref := memoTwins(t, st)
		seed := r.Int63()
		for step := 0; step < 6; step++ {
			rm, rr := rand.New(rand.NewSource(seed+int64(step))), rand.New(rand.NewSource(seed+int64(step)))
			want := quoteAll(rr, ref)
			require.Equal(t, want, quoteAll(rm, memo), "state %d step %d", s, step)
			for _, w := range want {
				outs++
				if len(w) > 4 && w[:4] == "err:" {
					errs++
				}
			}
			// a quote repeated on the same state is served from the memo and still equal
			rm, rr = rand.New(rand.NewSource(seed)), rand.New(rand.NewSource(seed))
			require.Equal(t, quoteAll(rr, ref), quoteAll(rm, memo), "state %d step %d repeat", s, step)
			if step%2 == 1 { // continue on clones that share the memo with their original
				memo, ref = memo.CloneState().(*PoolSimulator), ref.CloneState().(*PoolSimulator)
			}
			ms := rand.New(rand.NewSource(seed ^ int64(step)))
			mutate(t, ms, memo, ref)
			require.Equal(t, ref.Info.Reserves, memo.Info.Reserves)
		}
	}
}

// The memo is used: a repeated current-state D comes from the stored entry, and a change of reserves misses it.
func TestDMemoServesCurrentStateD(t *testing.T) {
	p := newClonePool(t)
	var vp1, d1 uint256.Int
	require.NoError(t, p.GetVirtualPriceU256(&vp1, &d1))
	e := p.dMemo.last.Load()
	require.NotNil(t, e)
	require.True(t, e.d.Eq(&d1))

	// poison the stored D: a hit must return it, which proves the Newton loop was skipped
	poisoned := &dMemoEntry{xp: append([]uint256.Int(nil), e.xp...), a: e.a, aPrecision: e.aPrecision}
	poisoned.d.AddUint64(&d1, 7)
	p.dMemo.last.Store(poisoned)
	var vp2, d2 uint256.Int
	require.NoError(t, p.GetVirtualPriceU256(&vp2, &d2))
	require.True(t, d2.Eq(&poisoned.d))

	// new reserves: a miss, recomputed from scratch
	p.dMemo.last.Store(e)
	cloneBaseOps["AddLiquidityU256"](t, p)
	var vp3, d3 uint256.Int
	require.NoError(t, p.GetVirtualPriceU256(&vp3, &d3))
	ref := newClonePool(t)
	ref.dMemo = nil
	cloneBaseOps["AddLiquidityU256"](t, ref)
	var vp4, d4 uint256.Int
	require.NoError(t, ref.GetVirtualPriceU256(&vp4, &d4))
	require.True(t, d3.Eq(&d4))
	require.False(t, d3.Eq(&d1))
}

// Trial balances (D1 of calc_token_amount) do not evict the current-state entry.
func TestDMemoTrialBalancesKeepEntry(t *testing.T) {
	p := newClonePool(t)
	var vp, d uint256.Int
	require.NoError(t, p.GetVirtualPriceU256(&vp, &d))
	e := p.dMemo.last.Load()
	amounts := make([]*big.Int, 3)
	for i := range amounts {
		amounts[i] = big.NewInt(1_000_000)
	}
	_, err := p.CalculateTokenAmount(amounts, true)
	require.NoError(t, err)
	require.Same(t, e, p.dMemo.last.Load())
}

// AddLiquidityU256 memoizes its D0 (current reserves) but not D1/D2 (the balances after the deposit).
func TestDMemoAddLiquidityKeepsCurrentEntry(t *testing.T) {
	p := newClonePool(t)
	amounts := make([]uint256.Int, 3)
	amounts[0].SetUint64(1_000_000)
	var mint uint256.Int
	fees := make([]uint256.Int, 3)
	require.NoError(t, p.CalculateTokenAmountU256(amounts, true, &mint, fees))
	e := p.dMemo.last.Load()
	require.NotNil(t, e)
	// AddLiquidityU256 changes the reserves after computing; its D0 is a hit on e and D1/D2 must not replace e
	_, err := p.AddLiquidityU256(amounts)
	require.NoError(t, err)
	require.Same(t, e, p.dMemo.last.Load())
}

func TestDMemoEntryMatches(t *testing.T) {
	one, two := uint256.NewInt(1), uint256.NewInt(2)
	e := &dMemoEntry{xp: []uint256.Int{*one}}
	e.a.Set(one)
	e.aPrecision.Set(one)
	require.True(t, e.matches([]uint256.Int{*one}, one, one))
	require.False(t, e.matches(nil, one, one))
	require.False(t, e.matches([]uint256.Int{*one, *one}, one, one))
	require.False(t, e.matches([]uint256.Int{*two}, one, one))
	require.False(t, e.matches([]uint256.Int{*one}, two, one))
	require.False(t, e.matches([]uint256.Int{*one}, one, two))
	empty := &dMemoEntry{}
	require.True(t, empty.matches(nil, new(uint256.Int), new(uint256.Int)))
}

// Off path: a simulator without a memo (nil) and a nil amp behave as getD.
func TestDMemoNilMemo(t *testing.T) {
	p := newClonePool(t)
	ref := newClonePool(t)
	p.dMemo = nil
	var a, b, da, db uint256.Int
	require.NoError(t, p.GetVirtualPriceU256(&a, &da))
	require.NoError(t, ref.GetVirtualPriceU256(&b, &db))
	require.True(t, a.Eq(&b) && da.Eq(&db))
	require.Nil(t, p.dMemo)
}

// A failing getD is never stored: the next call computes again and fails the same way.
func TestDMemoErrorNotStored(t *testing.T) {
	p := newClonePool(t)
	xp := []uint256.Int{*uint256.NewInt(0), *uint256.NewInt(5)}
	var d uint256.Int
	require.ErrorIs(t, p.getDCurrent(xp, uint256.NewInt(100), &d), ErrZero)
	require.Nil(t, p.dMemo.last.Load())
}

// Concurrent quotes on one state and its clones (which share the memo) while clones swap: race-free and equal to
// the unmemoized result. Run with -race.
func TestDMemoConcurrent(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	st := randMemoState(r)
	memo, ref := memoTwins(t, st)
	want := quoteAll(rand.New(rand.NewSource(9)), ref)
	var wg sync.WaitGroup
	errs := make(chan string, 64)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for k := 0; k < 20; k++ {
				if got := quoteAll(rand.New(rand.NewSource(9)), memo); fmt.Sprint(got) != fmt.Sprint(want) {
					errs <- fmt.Sprintf("goroutine %d: %v != %v", g, got, want)
					return
				}
				c := memo.CloneState().(*PoolSimulator)
				cr := ref.CloneState().(*PoolSimulator)
				rr := rand.New(rand.NewSource(int64(g*100 + k)))
				mutate(t, rr, c, cr)
				q := rand.New(rand.NewSource(int64(k)))
				q2 := rand.New(rand.NewSource(int64(k)))
				if a, b := quoteAll(q, c), quoteAll(q2, cr); fmt.Sprint(a) != fmt.Sprint(b) {
					errs <- fmt.Sprintf("clone %d/%d differs", g, k)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
}

func FuzzDMemoMatchesUnmemoized(f *testing.F) {
	for _, s := range []int64{1, 2, 3, 554, 1e9} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, seed int64) {
		r := rand.New(rand.NewSource(seed))
		memo, ref := memoTwins(t, randMemoState(r))
		for step := 0; step < 4; step++ {
			s := r.Int63()
			require.Equal(t, quoteAll(rand.New(rand.NewSource(s)), ref), quoteAll(rand.New(rand.NewSource(s)), memo))
			require.Equal(t, quoteAll(rand.New(rand.NewSource(s)), ref), quoteAll(rand.New(rand.NewSource(s)), memo))
			m := r.Int63()
			mutate(t, rand.New(rand.NewSource(m)), memo, ref)
		}
	})
}

// BenchmarkDMemo: the base-pool reads a meta pool repeats on one unchanged state, with and without the memo.
func BenchmarkDMemo(b *testing.B) {
	lp := uint256.MustFromDecimal("1000000000000000000000")
	amounts := []uint256.Int{*uint256.NewInt(1_000_000), {}, {}}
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
	}
	for _, name := range []string{"VirtualPrice", "WithdrawOneCoin", "TokenAmount"} {
		for _, on := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/memo=%v", name, on), func(b *testing.B) {
				p := newClonePool(b)
				if !on {
					p.dMemo = nil
				}
				b.ReportAllocs()
				for b.Loop() {
					ops[name](p)
				}
			})
		}
	}
}

// The memo keeps its own copy of xp: a caller reusing its slice for other balances must not change the stored key.
func TestDMemoCopiesXp(t *testing.T) {
	p := newClonePool(t)
	ref := newClonePool(t)
	ref.dMemo = nil
	a := p._A()
	xp := xpMem(p.extra.RateMultipliers, p.reserves)
	buf := append([]uint256.Int(nil), xp...)
	var d1 uint256.Int
	require.NoError(t, p.getDCurrent(buf, a, &d1))
	buf[0].Add(&buf[0], uint256.NewInt(1_000_000_000_000_000_000))
	var got, want uint256.Int
	require.NoError(t, p.getDCurrent(buf, a, &got))
	require.NoError(t, ref.getD(buf, a, &want))
	require.True(t, got.Eq(&want))
	require.False(t, got.Eq(&d1))
}
