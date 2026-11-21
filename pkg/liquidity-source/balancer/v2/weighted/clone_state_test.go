package weighted

import (
	"math/big"
	"math/rand"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	composablestable "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/composable-stable"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

const (
	cloneBAL  = "0xba100000625a3754423978a60c9317c58a424e3d"
	cloneWETH = "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2"
)

// newCloneTestSim is an 80/20 BAL/WETH weighted pool built from an entity.Pool.
func newCloneTestSim(t testing.TB) *PoolSimulator {
	t.Helper()
	e18 := uint256.NewInt(1e18)
	extra, err := json.Marshal(Extra{
		SwapFeePercentage:         uint256.NewInt(1e16),
		ProtocolSwapFeePercentage: uint256.NewInt(5e17),
		LastInvariant:             uint256.MustFromDecimal("1000000000000000000000000"),
		TotalSupply:               uint256.MustFromDecimal("2000000000000000000000000"),
	})
	require.NoError(t, err)
	staticExtra, err := json.Marshal(StaticExtra{
		PoolID:            "0x5c6ee304399dbdb9c8ef030ab642b10820db8f56000200000000000000000014",
		PoolType:          "Weighted",
		PoolTypeVer:       1,
		ScalingFactors:    []*uint256.Int{e18, e18},
		NormalizedWeights: []*uint256.Int{uint256.NewInt(8e17), uint256.NewInt(2e17)},
		Vault:             "0xba12222222228d8ba445958a75a0704d566bf2c8",
		BatchSwapEnabled:  true,
	})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(entity.Pool{
		Address:     "0x5c6ee304399dbdb9c8ef030ab642b10820db8f56",
		Exchange:    "balancer-v2-weighted",
		Type:        DexType,
		Reserves:    entity.PoolReserves{"20000000000000000000000000", "5000000000000000000000"},
		Tokens:      []*entity.PoolToken{{Address: cloneBAL, Swappable: true}, {Address: cloneWETH, Swappable: true}},
		Extra:       string(extra),
		StaticExtra: string(staticExtra),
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
			continue // a protocol limit, such as the cumulative max total in ratio: no swap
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
		basePool.(*PoolSimulator).totalAmountsIn = make([]*uint256.Int, 4)
		for k := range basePool.(*PoolSimulator).totalAmountsIn {
			basePool.(*PoolSimulator).totalAmountsIn[k] = uint256.NewInt(0)
		}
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

// A base pool without its own CloneState can't be cloned here: CloneState returns nil and the caller falls back to
// its generic clone, as for every weighted pool before.
func TestCloneStateFallsBackWhenABasePoolCannotClone(t *testing.T) {
	orig := newNestedPools(false)
	orig.basePools = map[string]shared.IBasePool{"bpt": uncloneableBase{&composablestable.PoolSimulator{}}}
	require.Nil(t, orig.CloneState())
}

// uncloneableBase is a base pool whose CloneState returns nil.
type uncloneableBase struct {
	*composablestable.PoolSimulator
}

func (uncloneableBase) CloneState() pool.IPoolSimulator { return nil }

func BenchmarkCloneState(b *testing.B) {
	sim := newCloneTestSim(b)
	b.ReportAllocs()
	for b.Loop() {
		_ = sim.CloneState()
	}
}
