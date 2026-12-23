package uniswapv4

import (
	"math/rand"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// BenchmarkAmtOutQuoterSampler quotes a sampler's sawtooth grid on a fresh quoter of a pool without a hook, with
// full results (CalcAmtOut) and with values (CalcAmtOutValue).
func BenchmarkAmtOutQuoterSampler(b *testing.B) {
	sim := newProtocolFeeTestPool(b, Slot0Data{ProtocolFee: packProtocolFee(1000, 1000), LpFee: 3000}, 3000,
		common.Address{}, nil)
	grid := testutil.AmtOutGrids(rand.New(rand.NewSource(7)), 100)[3]
	for _, value := range []bool{false, true} {
		b.Run(map[bool]string{false: "full", true: "value"}[value], func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				q := pool.NewAmtOutQuoter(sim, pfToken0, pfToken1).(*AmtOutQuoter)
				for _, x := range grid {
					params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: pfToken0, Amount: x},
						TokenOut: pfToken1}
					if value {
						_, _ = q.CalcAmtOutValue(params)
					} else {
						_, _ = q.CalcAmtOut(params)
					}
				}
			}
		})
	}
}
