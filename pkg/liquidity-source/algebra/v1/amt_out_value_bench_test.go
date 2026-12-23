package algebrav1

import (
	"math/rand"
	"testing"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// BenchmarkAmtOutQuoterSampler quotes a sampler's sawtooth grid on a fresh quoter per pool, with full results
// (CalcAmtOut) and with values (CalcAmtOutValue).
func BenchmarkAmtOutQuoterSampler(b *testing.B) {
	rng := rand.New(rand.NewSource(7))
	var sims []pool.IPoolSim
	for range 8 {
		sims = append(sims, pool.AsIPoolSim(randomAmtOutQuoterPool(b, rng)))
	}
	grid := testutil.AmtOutGrids(rng, 100)[3]
	for _, value := range []bool{false, true} {
		b.Run(map[bool]string{false: "full", true: "value"}[value], func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for _, sim := range sims {
					q := pool.NewAmtOutQuoter(sim, "a", "b").(*SwapCheckpoints)
					for _, x := range grid {
						params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: "a", Amount: x},
							TokenOut: "b"}
						if value {
							_, _ = q.CalcAmtOutValue(params)
						} else {
							_, _ = q.CalcAmtOut(params)
						}
					}
				}
			}
		})
	}
}
