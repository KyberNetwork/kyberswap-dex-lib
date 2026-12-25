package maverickv1

import (
	"crypto/sha256"
	"fmt"
	"math/big"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// goldenDigest was recorded from the implementation that deep-cloned every bin on each quote.
// Quotes, the state a swap leaves after UpdateBalance and clone independence must not change.
const goldenDigest = "ab5b18f4551c5779ab40f53ef4213ec397e4cc1697741c17361e499d3bc94b64"

func TestCalcAmountOutEquivalence(t *testing.T) {
	require.NoError(t, err)
	rng := rand.New(rand.NewSource(1))
	h := sha256.New()
	tokens := []string{"0x4200000000000000000000000000000000000006", "0x50c5725949a6f0c72e6c4a641f24049a917db0cb"}
	p := maverickPool.CloneState().(*PoolSimulator)
	before := fmt.Sprint(maverickPool.state.Bins, maverickPool.state.ActiveTick)
	var ok int
	for i := range 600 {
		in, out := tokens[i%2], tokens[1-i%2]
		amt := new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(40+rng.Intn(40))))
		tin := pool.TokenAmount{Token: in, Amount: amt}
		res, err := testutil.LegacySim{IPoolSim: p}.CalcAmountOut(testutil.CalcAmountOutParams{TokenAmountIn: tin, TokenOut: out})
		if err != nil {
			_, _ = fmt.Fprintln(h, "err", err)
			continue
		}
		ok++
		_, _ = fmt.Fprintln(h, res.TokenAmountOut.Amount, res.Gas, res.SwapInfo.(maverickSwapInfo).activeTick)
		if i%3 == 0 {
			c := p.CloneState().(*PoolSimulator)
			testutil.LegacySim{IPoolSim: p}.UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: tin, TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})
			_, _ = fmt.Fprintln(h, p.state.Bins, p.state.ActiveTick)
			// the clone taken before the update must not see it
			c2, err2 := testutil.LegacySim{IPoolSim: c}.CalcAmountOut(testutil.CalcAmountOutParams{TokenAmountIn: tin, TokenOut: out})
			require.NoError(t, err2)
			require.Equal(t, res.TokenAmountOut.Amount.String(), c2.TokenAmountOut.Amount.String())
		}
	}
	require.Greater(t, ok, 100)
	require.Equal(t, before, fmt.Sprint(maverickPool.state.Bins, maverickPool.state.ActiveTick), "quotes must not touch the source pool")
	got := fmt.Sprintf("%x", h.Sum(nil))
	if goldenDigest == "" {
		t.Fatalf("record digest: %s (ok=%d)", got, ok)
	}
	require.Equal(t, goldenDigest, got)
}

func BenchmarkCalcAmountOutQuote(b *testing.B) {
	param := testutil.CalcAmountOutParams{
		TokenAmountIn: pool.TokenAmount{Token: "0x4200000000000000000000000000000000000006", Amount: big.NewInt(100100100100100100)},
		TokenOut:      "0x50c5725949a6f0c72e6c4a641f24049a917db0cb",
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := (testutil.LegacySim{IPoolSim: maverickPool}).CalcAmountOut(param); err != nil {
			b.Fatal(err)
		}
	}
}
