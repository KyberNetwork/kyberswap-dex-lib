package base

import (
	"fmt"
	"math/rand"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func pow10(n int) *uint256.Int {
	return new(uint256.Int).Exp(uint256.NewInt(10), uint256.NewInt(uint64(n)))
}

// randomAmtOutQuoterPool is a base pool of 2 to 4 coins with reserves, decimals, A and fee drawn from rng:
// some reserves empty or far apart, so that solving for D fails, some pools with A ramping, and some
// whose ramp starts later, so that A fails.
func randomAmtOutQuoterPool(t *testing.T, rng *rand.Rand) *PoolSimulator {
	t.Helper()
	n := 2 + rng.Intn(3)
	var tokens []*entity.PoolToken
	var reserves, rates, mults []string
	var supply uint256.Int
	for i := range n {
		dec := []int{2, 6, 8, 18}[rng.Intn(4)]
		tokens = append(tokens, &entity.PoolToken{Address: fmt.Sprintf("t%d", i), Decimals: uint8(dec), Swappable: true})
		r := new(uint256.Int).Mul(uint256.NewInt(1+uint64(rng.Int63n(1_000_000_000))), pow10(dec+rng.Intn(4)))
		if rng.Intn(40) == 0 {
			r.SetUint64(uint64(rng.Intn(3)))
		}
		reserves = append(reserves, r.Dec())
		supply.Add(&supply, r)
		rates = append(rates, pow10(36-dec).Dec())
		mults = append(mults, pow10(18-dec).Dec())
	}
	reserves = append(reserves, supply.Dec())
	now := time.Now().Unix()
	a := []int64{1, 50, 1000, 20000, 500000, 5000000}[rng.Intn(6)]
	initialA, initialATime, futureATime := a, now-3600, int64(0)
	switch rng.Intn(6) {
	case 0: // ramping
		initialA, futureATime = 1+rng.Int63n(2*a), now+3600
	case 1: // a ramp that ended
		initialA, futureATime = 1+rng.Int63n(2*a), now-60
	case 2: // a ramp that has not started
		initialA, initialATime, futureATime = 1+rng.Int63n(2*a), now+60, now+3600
	}
	extra := fmt.Sprintf(`{"initialA":"%d","futureA":"%d","initialATime":%d,"futureATime":%d,"swapFee":"%d","adminFee":"5000000000"}`,
		initialA, a, initialATime, futureATime, rng.Int63n(50_000_000))
	p, err := NewPoolSimulator(entity.Pool{
		Address: "pool", Exchange: "curve-base", Type: "curve-base",
		Reserves: reserves, Tokens: tokens, Extra: extra,
		StaticExtra: fmt.Sprintf(`{"lpToken":"lp","aPrecision":"100","precisionMultipliers":["%s"],"rates":["%s"]}`,
			strings.Join(mults, `","`), strings.Join(rates, `","`)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func outQuoterAmounts(rng *rand.Rand) []*uint256.Int {
	var out []*uint256.Int
	for x := 1.0; x < 1e30; x *= 1.3 {
		out = append(out, uint256.MustFromDecimal(strconv.FormatFloat(x, 'f', 0, 64)))
	}
	for range 60 {
		z := &uint256.Int{rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()}
		out = append(out, z.Rsh(z, uint(255-rng.Intn(100))))
	}
	return out
}

func calcOutRecovered(q pool.IAmtOutQuoter, p pool.CalcAmtOutParams) (r *pool.CalcAmtOutResult, err error) {
	defer func() {
		if x := recover(); x != nil {
			r, err = nil, fmt.Errorf("panic: %v", x)
		}
	}()
	return q.CalcAmtOut(p)
}

// TestAmtOutQuoterMatchesCalcAmtOut quotes random pools through the amount-out quoter and through CalcAmtOut:
// every result and error must be the same.
func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(7))
	var quotes, failed int
	for range testutil.Rounds(150) {
		p := randomAmtOutQuoterPool(t, rng)
		toks := p.GetTokens()
		if rng.Intn(10) == 0 {
			toks = append(toks, "lp", "unknown")
		}
		for _, in := range toks {
			for _, out := range toks {
				q := pool.NewAmtOutQuoter(p, in, out)
				if q == nil {
					t.Fatal("no amount-out quoter")
				}
				for _, amt := range outQuoterAmounts(rng) {
					param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: *amt}, TokenOut: out}
					// While A ramps it changes every second, so a quote is checked against CalcAmtOut's
					// results just before and after it, until both of those fall in the same second.
					var want, got *pool.CalcAmtOutResult
					var wantErr, gotErr error
					for {
						want, wantErr = calcOutRecovered(p, param)
						got, gotErr = calcOutRecovered(q, param)
						again, againErr := calcOutRecovered(p, param)
						if fmt.Sprint(wantErr) == fmt.Sprint(againErr) && reflect.DeepEqual(want, again) {
							break
						}
					}
					quotes++
					if wantErr != nil {
						failed++
					}
					if fmt.Sprint(wantErr) != fmt.Sprint(gotErr) || !reflect.DeepEqual(want, got) {
						t.Fatalf("%s->%s %v: CalcAmtOut %+v, %v; amount-out quoter %+v, %v", in, out, amt, want, wantErr, got, gotErr)
					}
				}
			}
		}
	}
	t.Logf("%d quotes, %d of them errors", quotes, failed)
}
