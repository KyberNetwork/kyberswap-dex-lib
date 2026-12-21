package algebrav1

import (
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/KyberNetwork/int256"
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// randBelow is a random amount below n.
func randBelow(rng *rand.Rand, n *uint256.Int) *uint256.Int {
	z := &uint256.Int{rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()}
	return z.Mod(z, n)
}

// randBits is a random amount below 2^bits.
func randBits(rng *rand.Rand, bits int) *uint256.Int {
	z := &uint256.Int{rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()}
	return z.Rsh(z, uint(256-bits))
}

// randomAmtOutQuoterPool is an algebra-v1 pool with positions drawn from rng, some of them thin, sparse
// or away from the price.
func randomAmtOutQuoterPool(t *testing.T, rng *rand.Rand) *PoolSimulator {
	t.Helper()
	spacing := []int{1, 10, 60, 200}[rng.Intn(4)]
	tick := rng.Intn(400_000) - 200_000
	net := map[int]*int256.Int{}
	active := new(uint256.Int)
	for i, n := 0, 1+rng.Intn(30); i < n; i++ {
		lo := (tick/spacing - 1 - rng.Intn(1+rng.Intn(5000))) * spacing
		hi := (tick/spacing + 1 + rng.Intn(1+rng.Intn(5000))) * spacing
		if rng.Intn(4) == 0 {
			lo, hi = hi, hi+spacing*(1+rng.Intn(300))
		}
		liq := new(uint256.Int).Lsh(uint256.NewInt(1+uint64(rng.Int63n(1<<30))), uint(rng.Intn(70)))
		for _, e := range []struct {
			at   int
			sign int64
		}{{lo, 1}, {hi, -1}} {
			if net[e.at] == nil {
				net[e.at] = new(int256.Int)
			}
			net[e.at].Add(net[e.at], new(int256.Int).Mul((*int256.Int)(liq), int256.NewInt(e.sign)))
		}
		if lo <= tick && tick < hi {
			active.Add(active, liq)
		}
	}
	var at []int
	for i, n := range net {
		if !n.IsZero() {
			at = append(at, i)
		}
	}
	sort.Ints(at)
	var ticks []string
	for _, i := range at {
		gross := net[i].Clone()
		if gross.IsNegative() {
			gross.Neg(gross)
		}
		ticks = append(ticks, fmt.Sprintf(`{"Index":%d,"LiquidityGross":%s,"LiquidityNet":%s}`, i,
			gross.Dec(), net[i].Dec()))
	}
	var lo, hi v3Utils.Uint160
	_ = v3Utils.GetSqrtRatioAtTickV2(tick, &lo)
	_ = v3Utils.GetSqrtRatioAtTickV2(tick+1, &hi)
	price := new(uint256.Int).Add(&lo, randBelow(rng, new(uint256.Int).Sub(&hi, &lo)))
	extra := fmt.Sprintf(`{"liquidity":%s,"globalState":{"price":%s,"tick":%d,"feeZto":%d,"feeOtz":%d,`+
		`"community_fee_token0":%d,"community_fee_token1":%d,"unlocked":true},"ticks":[%s],"tickSpacing":%d}`,
		active.Dec(), price.Dec(), tick, rng.Intn(15000), rng.Intn(15000), rng.Intn(250), rng.Intn(250),
		strings.Join(ticks, ","), spacing)
	p, err := NewPoolSimulator(entity.Pool{Reserves: entity.PoolReserves{"1", "1"},
		Tokens: []*entity.PoolToken{{Address: "a"}, {Address: "b"}}, Extra: extra})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestAmtOutQuoterMatchesCalcAmtOut quotes random pools both ways through an amount-out quoter and through the
// pool's IPoolSim adapter, at amounts on a wide grid, at random, past int256 and around every step edge
// of the quoter's walk, in a shuffled order, and needs equal results and errors.
func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	quotes, edges := 0, 0
	for i := range testutil.Rounds(1500) {
		p := randomAmtOutQuoterPool(t, rng)
		sim := pool.AsIPoolSim(p)
		for _, in := range []string{"a", "b"} {
			out := map[string]string{"a": "b", "b": "a"}[in]
			q := pool.NewAmtOutQuoter(sim, in, out)
			if q == nil {
				t.Fatal("no amount-out quoter")
			}
			var amounts []*uint256.Int
			for x := 1.0; x < 1e60; x *= 1.4 {
				amounts = append(amounts, uint256.MustFromDecimal(strconv.FormatFloat(x, 'f', 0, 64)))
			}
			for j := 0; j < 50; j++ {
				amounts = append(amounts, randBits(rng, rng.Intn(200)))
			}
			amounts = append(amounts, new(uint256.Int).Lsh(uint256.NewInt(1), 255), new(uint256.Int).SetAllOne())
			rng.Shuffle(len(amounts), func(a, b int) { amounts[a], amounts[b] = amounts[b], amounts[a] })
			check := func(a *uint256.Int) {
				param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: *a}, TokenOut: out}
				want, errWant := sim.CalcAmtOut(param)
				got, errGot := q.CalcAmtOut(param)
				if fmt.Sprint(errWant) != fmt.Sprint(errGot) {
					t.Fatalf("pool %d %s %s: errors %v, %v", i, in, a, errWant, errGot)
				}
				if !reflect.DeepEqual(want, got) {
					t.Fatalf("pool %d %s %s: results differ:\n%+v\n%+v", i, in, a, want, got)
				}
				quotes++
			}
			for _, a := range amounts {
				check(a)
			}
			// Around every mark the quoter's walk made, now that the amounts above walked it.
			for _, l := range q.(*SwapCheckpoints).walks {
				if l == nil {
					continue
				}
				for _, m := range l.marks {
					for d := uint64(0); d <= 2; d++ {
						check(new(uint256.Int).AddUint64(&m.used, d))
						if !m.used.LtUint64(d) {
							check(new(uint256.Int).SubUint64(&m.used, d))
						}
						edges++
					}
				}
			}
		}
	}
	t.Logf("%d quotes equal, %d around step edges", quotes, edges)
}
