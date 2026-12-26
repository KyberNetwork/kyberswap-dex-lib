package iziswap

import (
	"math/big"
	"math/rand"
	"reflect"
	"sort"
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/iziswap/swap"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func randomAmtOutQuoterPool(rng *rand.Rand) *PoolSimulator {
	pointDelta := []int{1, 8, 40, 200}[rng.Intn(4)]
	current := rng.Intn(400_000) - 200_000
	aligned := func(pt int) int { return pt - ((pt%pointDelta)+pointDelta)%pointDelta }
	big2 := func(bits int) *big.Int {
		return new(big.Int).Lsh(big.NewInt(1+rng.Int63n(1<<30)), uint(rng.Intn(bits)))
	}

	deltas := map[int]*big.Int{}
	liquidity := new(big.Int)
	for n := rng.Intn(12); n > 0; n-- {
		lo := aligned(current - rng.Intn(3000))
		hi := lo + pointDelta*(1+rng.Intn(3000/pointDelta+1))
		if rng.Intn(3) == 0 {
			lo = aligned(current + 1 + rng.Intn(2500))
			hi = lo + pointDelta*(1+rng.Intn(40))
		}
		l := big2(70)
		for pt, d := range map[int]*big.Int{lo: l, hi: new(big.Int).Neg(l)} {
			if deltas[pt] == nil {
				deltas[pt] = new(big.Int)
			}
			deltas[pt].Add(deltas[pt], d)
		}
		if lo <= current && current < hi {
			liquidity.Add(liquidity, l)
		}
	}
	var liqs []swap.LiquidityPointU256
	for pt, d := range deltas {
		if d.Sign() != 0 {
			liqs = append(liqs, swap.LiquidityPointU256{LiqudityDelta: int256.MustFromBig(d), Point: pt})
		}
	}
	sort.Slice(liqs, func(i, j int) bool { return liqs[i].Point < liqs[j].Point })

	var orders []swap.LimitOrderPointU256
	seen := map[int]bool{}
	for n := rng.Intn(10); n > 0; n-- {
		pt := aligned(current + rng.Intn(4000) - 2000)
		if seen[pt] {
			continue
		}
		seen[pt] = true
		o := swap.LimitOrderPointU256{Point: pt, SellingX: new(uint256.Int), SellingY: new(uint256.Int)}
		if pt >= current && rng.Intn(5) > 0 {
			o.SellingX = uint256.MustFromBig(big2(60))
		}
		if pt <= current && rng.Intn(5) > 0 {
			o.SellingY = uint256.MustFromBig(big2(60))
		}
		orders = append(orders, o)
	}
	sort.Slice(orders, func(i, j int) bool { return orders[i].Point < orders[j].Point })

	liquidityX := new(big.Int)
	if liquidity.Sign() > 0 {
		switch rng.Intn(3) {
		case 0:
			liquidityX.Set(liquidity)
		case 1:
			liquidityX.Rand(rng, liquidity)
		}
	}
	return &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{Tokens: []string{"x", "y"}}},
		PoolInfo: swap.PoolInfoU256{
			CurrentPoint: current,
			PointDelta:   pointDelta,
			LeftMostPt:   -800_000,
			RightMostPt:  800_000,
			Fee:          []int{100, 400, 500, 2000, 3000, 10000}[rng.Intn(6)],
			Liquidity:    uint256.MustFromBig(liquidity),
			LiquidityX:   uint256.MustFromBig(liquidityX),
			Liquidities:  liqs,
			LimitOrders:  orders,
		},
	}
}

// TestAmtOutQuoterMatchesCalcAmtOut quotes random pools on both sides through an amount-out quoter and through
// CalcAmountOut, at amounts on a wide grid, at random, and around where each turn of the quoter's walk is
// reached, in a shuffled order, and needs equal results and errors.
func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	quotes, edges, marks := 0, 0, 0
	for i := range testutil.Rounds(1500) {
		p := randomAmtOutQuoterPool(rng)
		for _, in := range []string{"x", "y"} {
			out := map[string]string{"x": "y", "y": "x"}[in]
			sim := pool.AsIPoolSim(p)
			q := pool.NewAmtOutQuoter(sim, in, out)
			if q == nil {
				t.Fatal("no amount-out quoter")
			}
			var amounts []*big.Int
			for x := 1.0; x < 1e40; x *= 1.4 {
				a, _ := big.NewFloat(x).Int(nil)
				amounts = append(amounts, a)
			}
			for j := 0; j < 50; j++ {
				amounts = append(amounts, new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(rng.Intn(140)))))
			}
			limit := p.PoolInfo.CurrentPoint + SIMULATOR_PT_RANGE
			if in == "x" {
				limit = p.PoolInfo.CurrentPoint - SIMULATOR_PT_RANGE
			}
			l := p.walkOut(limit, in == "x")
			marks += len(l.marks)
			for _, m := range l.marks {
				for _, at := range []*uint256.Int{&m.used, &m.reach} {
					for d := int64(-2); d <= 2; d++ {
						a := new(big.Int).Add(at.ToBig(), big.NewInt(d))
						if a.Sign() >= 0 {
							amounts = append(amounts, a)
							edges++
						}
					}
				}
			}
			rng.Shuffle(len(amounts), func(a, b int) { amounts[a], amounts[b] = amounts[b], amounts[a] })
			for _, a := range amounts {
				amt, overflow := uint256.FromBig(a)
				if overflow {
					continue
				}
				param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: *amt}, TokenOut: out}
				want, errWant := sim.CalcAmtOut(param)
				got, errGot := q.CalcAmtOut(param)
				if !reflect.DeepEqual(errWant, errGot) {
					t.Fatalf("pool %d %s %s: errors %v, %v", i, in, a, errWant, errGot)
				}
				if !reflect.DeepEqual(want, got) {
					t.Fatalf("pool %d %s %s: results differ:\n%+v\n%+v", i, in, a, want, got)
				}
				quotes++
			}
		}
	}
	t.Logf("%d quotes equal, %d around reached turns, %d marks", quotes, edges, marks)
}
