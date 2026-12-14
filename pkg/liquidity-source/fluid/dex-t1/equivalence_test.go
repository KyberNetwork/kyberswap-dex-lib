package dexT1

import (
	"crypto/sha256"
	"fmt"
	"math/big"
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// goldenDigest was recorded from the implementation that cloned every reserve and limit on each quote.
// A quote must keep returning the same amounts and the same SwapInfo, and must never touch the pool state.
const goldenDigest = "25eb718fd7b01910f2d3cda4437eb61ba6fef62bf55ce553d65a7c5e959acc76"

func equivalencePools() []*PoolSimulator {
	var pools []*PoolSimulator
	for mode := range 3 { // 0 both pools, 1 collateral only, 2 debt only
		p := newSplitRoutingPool()
		p.SyncTimestamp = time.Now().Unix()
		switch mode {
		case 1:
			p.DebtReserves = DebtReserves{Token0Debt: new(big.Int), Token1Debt: new(big.Int), Token0RealReserves: new(big.Int),
				Token1RealReserves: new(big.Int), Token0ImaginaryReserves: new(big.Int), Token1ImaginaryReserves: new(big.Int)}
		case 2:
			p.CollateralReserves = CollateralReserves{Token0RealReserves: new(big.Int), Token1RealReserves: new(big.Int),
				Token0ImaginaryReserves: new(big.Int), Token1ImaginaryReserves: new(big.Int)}
		}
		pools = append(pools, p)
	}
	return pools
}

func TestCalcAmountOutEquivalence(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	h := sha256.New()
	for _, p := range equivalencePools() {
		before := fmt.Sprint(p.CollateralReserves, p.DebtReserves, p.DexLimits, p.Info.Reserves)
		for i := range 400 {
			in, out := p.Info.Tokens[i%2], p.Info.Tokens[1-i%2]
			amt := new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(40+rng.Intn(18))))
			tin := poolpkg.TokenAmount{Token: in, Amount: amt}
			res, err := p.CalcAmountOut(poolpkg.CalcAmountOutParams{TokenAmountIn: tin, TokenOut: out})
			if err != nil {
				_, _ = fmt.Fprintln(h, "err", err)
				continue
			}
			_, _ = fmt.Fprintln(h, res.TokenAmountOut.Amount, res.Fee.Amount, res.Gas, res.SwapInfo)
			if i%3 == 0 {
				p.UpdateBalance(poolpkg.UpdateBalanceParams{TokenAmountIn: tin, TokenAmountOut: *res.TokenAmountOut, SwapInfo: res.SwapInfo})
			}
			// a quote must not touch the state: a clone taken now must still match after a later quote
			c := p.CloneState().(*PoolSimulator)
			snap := fmt.Sprint(c.CollateralReserves, c.DebtReserves, c.DexLimits)
			_, _ = p.CalcAmountOut(poolpkg.CalcAmountOutParams{TokenAmountIn: tin, TokenOut: out})
			require.Equal(t, snap, fmt.Sprint(p.CollateralReserves, p.DebtReserves, p.DexLimits))
		}
		_, _ = fmt.Fprintln(h, before, p.CollateralReserves, p.DebtReserves, p.DexLimits, p.Info.Reserves)
	}
	got := fmt.Sprintf("%x", h.Sum(nil))
	if goldenDigest == "" {
		t.Fatalf("record digest: %s", got)
	}
	require.Equal(t, goldenDigest, got)
}

func BenchmarkCalcAmountOut(b *testing.B) {
	for i, name := range []string{"both", "collateral", "debt"} {
		p := equivalencePools()[i]
		param := poolpkg.CalcAmountOutParams{
			TokenAmountIn: poolpkg.TokenAmount{Token: p.Info.Tokens[0], Amount: big.NewInt(300_000_000_000_000_000)},
			TokenOut:      p.Info.Tokens[1],
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := p.CalcAmountOut(param); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
