package cl

import (
	"encoding/json"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// BenchmarkAmtOutQuoterSampler quotes a sampler's sawtooth grid on a fresh quoter of the sample pool (dex-lib's
// base hook), with full results (CalcAmtOut) and with values (CalcAmtOutValue).
func BenchmarkAmtOutQuoterSampler(b *testing.B) {
	var ent entity.Pool
	require.NoError(b, json.Unmarshal([]byte(poolData), &ent))
	p, err := NewPoolSimulator(ent, 56)
	require.NoError(b, err)
	a, o := p.Info.Tokens[0], p.Info.Tokens[1]
	grid := testutil.AmtOutGrids(rand.New(rand.NewSource(7)), 100)[3]
	for _, value := range []bool{false, true} {
		b.Run(map[bool]string{false: "full", true: "value"}[value], func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				q := pool.NewAmtOutQuoter(p, a, o).(*AmtOutQuoter)
				for _, x := range grid {
					params := pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: a, Amount: x}, TokenOut: o}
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
