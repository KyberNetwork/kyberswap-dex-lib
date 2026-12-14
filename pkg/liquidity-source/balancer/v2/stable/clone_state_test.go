package stable

import (
	"math/big"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	composablestable "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/composable-stable"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// newCloneTestSim is the wstETH/WETH MetaStable pool built from an entity.Pool.
func newCloneTestSim(t testing.TB) *PoolSimulator {
	t.Helper()
	sim, err := NewPoolSimulator(entity.Pool{
		Address:  "0x851523a36690bf267bbfec389c823072d82921a9",
		Exchange: "balancer-v2-stable",
		Type:     DexType,
		Reserves: entity.PoolReserves{"1152882153159026494", "873225053252443292"},
		Tokens: []*entity.PoolToken{
			{Address: "0x7f39c581f595b53c5cb19bd0b3f8da6c935e2ca0", Swappable: true},
			{Address: "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2", Swappable: true},
		},
		Extra: `{"amp":"0xf4240","swapFeePercentage":"0x16bcc41e90000",` +
			`"scalingFactors":["0xFFB10F9BCF7D41A","0xde0b6b3a7640000"],"paused":false}`,
		StaticExtra: `{"poolId":"0x851523a36690bf267bbfec389c823072d82921a90002000000000000000001ed",` +
			`"poolType":"MetaStable","poolTypeVersion":1,"poolSpecialization":2,` +
			`"vault":"0xba12222222228d8ba445958a75a0704d566bf2c8"}`,
	}, nil)
	require.NoError(t, err)
	return sim
}

// A clone takes swaps without touching the pool it came from: through 20 random swaps on the clone, the clone must
// stay deep-equal to a second pool built from the same entity that takes the same swaps, quoting the same, and the
// pool it came from deep-equal to an untouched third one.
func TestCloneStateIsolatesSwaps(t *testing.T) {
	orig, twin, untouched := newCloneTestSim(t), newCloneTestSim(t), newCloneTestSim(t)
	clone := orig.CloneState().(*PoolSimulator)
	rng := rand.New(rand.NewSource(1))

	for swap := range 20 {
		in := rng.Intn(2)
		amount := new(big.Int).Div(new(big.Int).Mul(clone.Info.Reserves[in], big.NewInt(1+rng.Int63n(100))),
			big.NewInt(1000))
		params := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: clone.Info.Tokens[in],
			Amount: amount}, TokenOut: clone.Info.Tokens[1-in]}
		want, wantErr := twin.CalcAmountOut(params)
		got, gotErr := clone.CalcAmountOut(params)
		require.Equal(t, wantErr, gotErr, "swap %d", swap)
		if wantErr != nil {
			continue
		}
		require.Zero(t, want.TokenAmountOut.Amount.Cmp(got.TokenAmountOut.Amount), "swap %d", swap)

		for _, s := range []*PoolSimulator{twin, clone} {
			s.UpdateBalance(pool.UpdateBalanceParams{TokenAmountIn: params.TokenAmountIn,
				TokenAmountOut: *got.TokenAmountOut, Fee: *got.Fee, SwapInfo: got.SwapInfo})
		}
		require.Equal(t, twin, clone, "swap %d", swap)
		require.Equal(t, untouched, orig, "swap %d", swap)
	}
}

// A hop through a base pool updates the base pool in place, and SetBasePool writes the map: the clone needs its own
// base pools and map, each base pool its own state.
func TestCloneStateClonesBasePools(t *testing.T) {
	orig := newNestedPools(true)
	orig.Info.Reserves = []*big.Int{big.NewInt(1e18), big.NewInt(1e18), big.NewInt(1e18)}
	for _, basePool := range orig.basePools {
		basePool.(*PoolSimulator).Info.Reserves = []*big.Int{big.NewInt(1e18), big.NewInt(1e18), big.NewInt(1e18),
			big.NewInt(1e18)}
	}
	clone := orig.CloneState().(*PoolSimulator)
	require.Len(t, clone.basePools, len(orig.basePools))

	clone.basePools["bpt"].UpdateBalance(pool.UpdateBalanceParams{
		TokenAmountIn:  pool.TokenAmount{Token: "dai", Amount: big.NewInt(5)},
		TokenAmountOut: pool.TokenAmount{Token: "usdc", Amount: big.NewInt(3)},
		SwapInfo:       shared.SwapInfo{},
	})
	require.Zero(t, orig.basePools["bpt"].(*PoolSimulator).Info.Reserves[0].Cmp(big.NewInt(1e18)))
	require.Zero(t, clone.basePools["bpt"].(*PoolSimulator).Info.Reserves[0].Cmp(big.NewInt(1e18+5)))

	clone.SetBasePool(&PoolSimulator{Info: pool.PoolInfo{Address: "bpt3"}})
	require.NotContains(t, orig.basePools, "bpt3")
	require.Contains(t, clone.basePools, "bpt3")
}

// A base pool without its own CloneState (composable stable has none) can't be cloned here: CloneState returns nil
// and the caller falls back to its generic clone, as for every stable pool before.
func TestCloneStateFallsBackWhenABasePoolCannotClone(t *testing.T) {
	orig := newNestedPools(false)
	orig.basePools = map[string]shared.IBasePool{"bpt": &composablestable.PoolSimulator{}}
	require.Nil(t, orig.CloneState())
}

func BenchmarkCloneState(b *testing.B) {
	sim := newCloneTestSim(b)
	b.ReportAllocs()
	for b.Loop() {
		_ = sim.CloneState()
	}
}
