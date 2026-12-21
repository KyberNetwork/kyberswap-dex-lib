package liquiditybookv21

import (
	"math/rand"
	"reflect"
	"strconv"
	"testing"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func randomAmtOutQuoterPool(rng *rand.Rand) *PoolSimulator {
	active := uint32(1<<23) + uint32(rng.Intn(2000)) - 1000
	var bins []BinU256
	n := 1 + rng.Intn(120)
	id := active - uint32(rng.Intn(n))
	for i := 0; i < n; i++ {
		res := func(on bool) *uint256.Int {
			if !on || rng.Intn(8) == 0 {
				return new(uint256.Int)
			}
			return new(uint256.Int).Lsh(uint256.NewInt(1+uint64(rng.Int63n(1<<30))), uint(rng.Intn(70)))
		}
		bins = append(bins, BinU256{ID: id, ReserveX: res(id >= active), ReserveY: res(id <= active)})
		id += 1 + uint32(rng.Intn(3))
	}
	return &PoolSimulator{
		Pool:           pool.Pool{Info: pool.PoolInfo{Tokens: []string{"x", "y"}}},
		blockTimestamp: 1_000_000,
		staticFeeParams: staticFeeParams{BaseFactor: uint16(rng.Intn(20000)), FilterPeriod: 30, DecayPeriod: 600,
			ReductionFactor: 5000, VariableFeeControl: uint32(rng.Intn(2_000_000)),
			ProtocolShare: uint16(rng.Intn(2500)), MaxVolatilityAccumulator: uint32(rng.Intn(400_000))},
		variableFeeParams: variableFeeParams{VolatilityAccumulator: uint32(rng.Intn(200_000)),
			VolatilityReference: uint32(rng.Intn(100_000)), IdReference: active - 5 + uint32(rng.Intn(10)),
			TimeOfLastUpdate: 1_000_000 - uint64(rng.Intn(1200))},
		activeBinID: active,
		binStep:     []uint16{1, 5, 10, 25, 100}[rng.Intn(5)],
		bins:        bins,
	}
}

// randBits is a random amount below 2^bits.
func randBits(rng *rand.Rand, bits int) *uint256.Int {
	z := &uint256.Int{rng.Uint64(), rng.Uint64(), rng.Uint64(), rng.Uint64()}
	return z.Rsh(z, uint(256-bits))
}

// gridAmounts are the amounts on a wide geometric grid, rounded to whole units.
func gridAmounts() []*uint256.Int {
	var amounts []*uint256.Int
	for x := 1.0; x < 1e45; x *= 1.4 {
		amounts = append(amounts, uint256.MustFromDecimal(strconv.FormatFloat(x, 'f', 0, 64)))
	}
	return amounts
}

// TestAmtOutQuoterMatchesCalcAmtOut quotes random pools on both sides through an amount-out quoter and through
// the pool's IPoolSim adapter, at amounts on a wide grid, at random, and around every bin edge of the
// quoter's walk, in a shuffled order, and needs equal results and errors.
func TestAmtOutQuoterMatchesCalcAmtOut(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	quotes, edges := 0, 0
	for i := range testutil.Rounds(1500) {
		p := randomAmtOutQuoterPool(rng)
		sim := pool.AsIPoolSim(p)
		for _, in := range []string{"x", "y"} {
			out := map[string]string{"x": "y", "y": "x"}[in]
			q := pool.NewAmtOutQuoter(sim, in, out)
			if q == nil {
				t.Fatal("no amount-out quoter")
			}
			amounts := gridAmounts()
			for j := 0; j < 50; j++ {
				amounts = append(amounts, randBits(rng, rng.Intn(150)))
			}
			l := p.walkOut(in == "x")
			for _, m := range l.marks {
				for d := uint64(0); d <= 2; d++ {
					amounts = append(amounts, new(uint256.Int).AddUint64(&m.used, d))
					if !m.used.LtUint64(d) {
						amounts = append(amounts, new(uint256.Int).SubUint64(&m.used, d))
					}
					edges++
				}
			}
			rng.Shuffle(len(amounts), func(a, b int) { amounts[a], amounts[b] = amounts[b], amounts[a] })
			for _, a := range amounts {
				param := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in, Amount: *a}, TokenOut: out}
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
