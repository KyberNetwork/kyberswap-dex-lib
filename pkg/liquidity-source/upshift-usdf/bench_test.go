package upshiftusdf

import (
	"math/big"
	"testing"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

func BenchmarkCalcAmountOut(b *testing.B) {
	sim := newSim(b, staleExtra(), 1792142262)
	params := testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: USDC, Amount: big.NewInt(1_000_000_000)}, TokenOut: USDF}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := (testutil.LegacySim{IPoolSim: sim}).CalcAmountOut(params); err != nil {
			b.Fatal(err)
		}
	}
}
