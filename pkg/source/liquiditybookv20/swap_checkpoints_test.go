package liquiditybookv20

import (
	"math/big"
	"math/rand"
	"reflect"
	"testing"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func randomAmtOutQuoterPool(rng *rand.Rand) *PoolSimulator {
	active := uint32(1<<23) + uint32(rng.Intn(2000)) - 1000
	var bins []Bin
	n := 1 + rng.Intn(120)
	id := active - uint32(rng.Intn(n))
	for i := 0; i < n; i++ {
		res := func(on bool) *big.Int {
			if !on || rng.Intn(8) == 0 {
				return new(big.Int)
			}
			return new(big.Int).Lsh(big.NewInt(1+rng.Int63n(1<<30)), uint(rng.Intn(70)))
		}
		bins = append(bins, Bin{ID: id, ReserveX: res(id >= active), ReserveY: res(id <= active)})
		id += 1 + uint32(rng.Intn(3))
	}
	return &PoolSimulator{
		Pool:           pool.Pool{Info: pool.PoolInfo{Tokens: []string{"x", "y"}}},
		blockTimestamp: 1_000_000,
		feeParams: feeParameters{BinStep: []uint16{1, 5, 10, 25, 100}[rng.Intn(5)],
			BaseFactor: uint16(rng.Intn(20000)), FilterPeriod: 30, DecayPeriod: 600, ReductionFactor: 5000,
			VariableFeeControl: uint32(rng.Intn(2_000_000)), ProtocolShare: uint16(rng.Intn(2500)),
			MaxVolatilityAccumulated: uint32(rng.Intn(400_000)), VolatilityAccumulated: uint32(rng.Intn(200_000)),
			VolatilityReference: uint32(rng.Intn(100_000)), IndexRef: active - 5 + uint32(rng.Intn(10)),
			Time: 1_000_000 - uint64(rng.Intn(1200))},
		activeBinID: active,
		bins:        bins,
	}
}

// TestAmtOutQuoterMatchesCalcAmtOut quotes random pools on both sides through an amount-out quoter and
// through CalcAmountOut, at amounts on a wide grid, at random, and around every bin edge of the
// quoter's walk, in a shuffled order, and needs equal results and errors.
func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	quotes, edges := 0, 0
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
			for x := 1.0; x < 1e45; x *= 1.4 {
				a, _ := big.NewFloat(x).Int(nil)
				amounts = append(amounts, a)
			}
			for j := 0; j < 50; j++ {
				amounts = append(amounts, new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(rng.Intn(150)))))
			}
			l := p.walkOut(in == "x")
			for _, m := range l.marks {
				for d := int64(-2); d <= 2; d++ {
					a := new(big.Int).Add(m.used, big.NewInt(d))
					if a.Sign() >= 0 {
						amounts = append(amounts, a)
						edges++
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
	t.Logf("%d quotes equal, %d around bin edges", quotes, edges)
}
