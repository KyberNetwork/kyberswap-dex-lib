package uniswapv3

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
	var sims []*PoolSimulator
	for len(sims) < 8 {
		if sim := randomQuoterSim(b, rng); sim != nil {
			sims = append(sims, sim)
		}
	}
	grid := testutil.AmtOutGrids(rng, 100)[3]
	for _, value := range []bool{false, true} {
		b.Run(map[bool]string{false: "full", true: "value"}[value], func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for _, sim := range sims {
					q := pool.NewAmtOutQuoter(sim, "a", "b").(*AmtOutQuoter)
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
