package dexT1

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// Fix 6: hot-path cost of CalcAmountOut on the wei-exact ChainState path vs the legacy path, measured
// against origin/main (workr6/old). The ChainState path evolves the Liquidity words and re-derives
// reserves/limits per quote; if that is much slower than legacy the derive/limits work moves into
// UpdateBalance (carried in SwapInfo).
func BenchmarkCalcAmountOut_ChainState(b *testing.B) {
	var ep entity.Pool
	if err := json.Unmarshal([]byte(chainFixturePool), &ep); err != nil {
		b.Fatal(err)
	}
	amt := big.NewInt(1_000_000_000_000_000_000)
	for _, name := range []string{"chainState", "legacy"} {
		sim, err := NewPoolSimulator(ep)
		if err != nil {
			b.Fatal(err)
		}
		if name == "legacy" {
			sim.ChainState = nil
		}
		param := pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: sim.Info.Tokens[1], Amount: amt},
			TokenOut:      sim.Info.Tokens[0],
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := sim.CalcAmountOut(param); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
