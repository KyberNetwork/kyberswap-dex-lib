package llamma

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func randomAmtOutQuoterPool(t *testing.T, rng *rand.Rand) *PoolSimulator {
	a := []int{30, 50, 100}[rng.Intn(3)]
	active := rng.Intn(60) - 20
	basePrice := 1e3 + rng.Float64()*3e3
	pUp := basePrice * math.Pow(float64(a-1)/float64(a), float64(active))
	po := pUp * (0.96 + rng.Float64()*0.08)
	wei := func(x float64) string { b, _ := big.NewFloat(x * 1e18).Int(nil); return b.String() }
	amt := func(bits int) string {
		if rng.Intn(6) == 0 {
			return "0"
		}
		return new(big.Int).Lsh(big.NewInt(1+rng.Int63n(1<<30)), uint(rng.Intn(bits))).String()
	}
	minBand, maxBand := active-rng.Intn(30), active+rng.Intn(60)
	var bands []string
	for i := minBand; i <= maxBand; i++ {
		x, y := "0", "0"
		if i <= active {
			x = amt(60)
		}
		if i >= active {
			y = amt(50)
		}
		bands = append(bands, fmt.Sprintf(`{"i":%d,"x":"%s","y":"%s"}`, i, x, y))
	}
	decimals := []uint8{18, 6, 8}[rng.Intn(3)]
	extra := fmt.Sprintf(`{"basePrice":"%s","priceOracle":"%s","fee":"%d","adminFee":"%d","adminFeesX":"0",`+
		`"adminFeesY":"0","activeBand":%d,"minBand":%d,"maxBand":%d,"bands":[%s],"availableBalances":["0","0"]}`,
		wei(basePrice), wei(po), 1e15+rng.Int63n(2e16), rng.Int63n(2e17), active, minBand, maxBand,
		strings.Join(bands, ","))
	p, err := NewPoolSimulator(entity.Pool{
		Exchange:    "curve-llamma",
		Type:        DexType,
		Reserves:    []string{"0", "0"},
		Tokens:      []*entity.PoolToken{{Address: "b", Decimals: 18}, {Address: "c", Decimals: decimals}},
		Extra:       extra,
		StaticExtra: fmt.Sprintf(`{"A":"%d","useDynamicFee":%v}`, a, rng.Intn(2) == 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestAmtOutQuoterMatchesCalcAmtOut quotes random pools on both sides through an amount-out quoter and through
// CalcAmountOut, at amounts on a wide grid, at random, and around where each band of the quoter's walk is
// reached, in a shuffled order, and needs equal results and errors.
func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	quotes, edges, marks := 0, 0, 0
	for i := range testutil.Rounds(800) {
		p := randomAmtOutQuoterPool(t, rng)
		for _, in := range []string{"b", "c"} {
			out := map[string]string{"b": "c", "c": "b"}[in]
			inIdx := p.GetTokenIndex(in)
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
			prec := p.getTokenPrecision(inIdx)
			outPrec := p.getTokenPrecision(1 - inIdx)
			l, err := p.walkOut(inIdx, p.Po, prec, outPrec)
			if err != nil {
				t.Fatal(err)
			}
			marks += len(l.marks)
			for _, m := range l.marks {
				for _, at := range []*uint256.Int{&m.used, &m.reach} {
					a := new(big.Int).Div(at.ToBig(), prec.ToBig())
					for d := int64(-2); d <= 2; d++ {
						if b := new(big.Int).Add(a, big.NewInt(d)); b.Sign() >= 0 {
							amounts = append(amounts, b)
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
	t.Logf("%d quotes equal, %d around reached bands, %d marks", quotes, edges, marks)
}
