package stableng

import (
	"fmt"
	"math/big"
	mrand "math/rand"
	"math/rand/v2"
	"reflect"
	"strconv"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

type quoteOutcome struct {
	res      *pool.CalcAmtOutResult
	err      string
	panicked string
}

func quoteWith(f func(pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error),
	param pool.CalcAmtOutParams) (o quoteOutcome) {
	defer func() {
		if r := recover(); r != nil {
			o.panicked = fmt.Sprint(r)
		}
	}()
	res, err := f(param)
	o.res = res
	if err != nil {
		o.err = err.Error()
	}
	return o
}

// randomPreparedQuoterPool is one of the d-cache test pools with reserves scaled or emptied at random, A
// steady, ramping, past a ramp or before one, the D cache on or off, and its clock read from clock.
func randomPreparedQuoterPool(t *testing.T, rng *rand.Rand, clock *int64) *PoolSimulator {
	t.Helper()
	const now = int64(1_800_000_000)
	ramp := rng.IntN(5)
	s := newDCacheTestPool(t, dCacheTestPools[rng.IntN(len(dCacheTestPools))], func(p *entity.Pool) {
		for k := range p.Reserves[:len(p.Tokens)] {
			r, _ := new(big.Int).SetString(p.Reserves[k], 10)
			switch rng.IntN(12) {
			case 0:
				r.SetInt64(int64(rng.IntN(3)))
			case 1:
				r.Lsh(r, uint(rng.IntN(120)))
			default:
				r.Mul(r, big.NewInt(1+rng.Int64N(100)))
				r.Div(r, big.NewInt(1+rng.Int64N(100)))
			}
			p.Reserves[k] = r.String()
		}
		a := []int{1, 50, 1000, 100000, 500000}[rng.IntN(5)]
		initialA, initialATime, futureATime := a, now-3600, int64(0)
		switch ramp {
		case 1: // ramping
			initialA, futureATime = 1+rng.IntN(2*a), now+3600
		case 2: // a ramp that ended
			initialA, futureATime = 1+rng.IntN(2*a), now-60
		case 3: // a ramp that has not started
			initialA, initialATime, futureATime = 1+rng.IntN(2*a), now+60, now+3600
		}
		var extra map[string]any
		if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
			t.Fatal(err)
		}
		extra["InitialA"], extra["FutureA"] = strconv.Itoa(initialA), strconv.Itoa(a)
		extra["InitialATime"], extra["FutureATime"] = initialATime, futureATime
		b, _ := json.Marshal(extra)
		p.Extra = string(b)
	})
	*clock = now
	s.now = func() int64 { return *clock }
	s.cacheD()
	if rng.IntN(4) == 0 {
		s.dCache.ok = false
	}
	return s
}

// TestPreparedQuoterMatchesCalcAmtOut quotes random pools in every direction through a prepared quoter and
// through CalcAmtOut, at a wide grid of amounts, at random ones and in shuffled order, and needs the same
// result, swap info, error and panic, also when the quoter is asked for another direction.
func TestPreparedQuoterMatchesCalcAmtOut(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	bigRng := mrand.New(mrand.NewSource(3))
	quotes, valid := 0, 0
	for n := range testutil.Rounds(400) {
		var clock int64
		s := randomPreparedQuoterPool(t, rng, &clock)
		tokens := s.Info.Tokens
		for i, in := range tokens {
			for j, out := range tokens {
				if i == j {
					continue
				}
				q := pool.NewAmtOutQuoter(s, in, out)
				if q == nil {
					t.Fatal("no amount-out quoter")
				}
				var amounts []*big.Int
				for x := 1.0; x < 1e40; x *= 1.5 {
					a, _ := big.NewFloat(x).Int(nil)
					amounts = append(amounts, a)
				}
				for range 30 {
					amounts = append(amounts, new(big.Int).Rand(bigRng, new(big.Int).Lsh(big.NewInt(1), uint(rng.IntN(200)))))
				}
				rng.Shuffle(len(amounts), func(a, b int) { amounts[a], amounts[b] = amounts[b], amounts[a] })
				other := tokens[rng.IntN(len(tokens))]
				for _, a := range amounts {
					clock += int64(rng.IntN(120)) // time passes between quotes, as A ramps
					amt, overflow := uint256.FromBig(a)
					if overflow {
						continue
					}
					for _, to := range []string{out, other} {
						param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: *amt}, TokenOut: to}
						want, got := quoteWith(s.CalcAmtOut, param), quoteWith(q.CalcAmtOut, param)
						if !reflect.DeepEqual(want, got) {
							t.Fatalf("pool %d %s->%s %s: CalcAmtOut %+v, quoter %+v", n, in, to, a, want, got)
						}
						if want.err == "" && want.panicked == "" {
							valid++
						}
						quotes++
					}
				}
			}
		}
	}
	t.Logf("%d quotes equal, %d with a result", quotes, valid)
}
