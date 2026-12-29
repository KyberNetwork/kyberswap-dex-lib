package balancerv1

import (
	"math/big"
	"math/rand"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

const (
	cloneWETH = "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2"
	cloneWBTC = "0x2260fac5e5542a773aa44fbcfedf7c193bc2c599"
)

// newCloneTestSim is the WETH/WBTC pool of TestPoolSimulator_UpdateBalance, built from an entity.Pool.
func newCloneTestSim(t testing.TB) *PoolSimulator {
	t.Helper()
	extra, err := json.Marshal(PoolExtra{
		Records: map[string]Record{
			cloneWETH: {Bound: true, Balance: uint256.MustFromDecimal("181453339134494385762"),
				Denorm: uint256.MustFromDecimal("25000000000000000000")},
			cloneWBTC: {Bound: true, Balance: uint256.MustFromDecimal("982184296"),
				Denorm: uint256.MustFromDecimal("25000000000000000000")},
		},
		PublicSwap: true,
		SwapFee:    uint256.MustFromDecimal("4000000000000000"),
	})
	require.NoError(t, err)
	sim, err := NewPoolSimulator(entity.Pool{
		Address:  "0x1111111111111111111111111111111111111111",
		Exchange: "balancer-v1",
		Type:     DexType,
		Reserves: entity.PoolReserves{"181453339134494385762", "982184296"},
		Tokens:   []*entity.PoolToken{{Address: cloneWETH, Swappable: true}, {Address: cloneWBTC, Swappable: true}},
		Extra:    string(extra),
	})
	require.NoError(t, err)
	return sim
}

// A clone takes swaps without touching the pool it came from: through 20 random swaps on the clone, the clone must
// stay deep-equal to a second pool built from the same entity that takes the same swaps, quoting the same, and the
// pool it came from deep-equal to an untouched third one.
func TestCloneStateIsolatesSwaps(t *testing.T) {
	orig, twin, untouched := newCloneTestSim(t), newCloneTestSim(t), newCloneTestSim(t)
	clone := orig.CloneState().(*PoolSimulator)
	tokens := []string{cloneWETH, cloneWBTC}
	rng := rand.New(rand.NewSource(1))

	for swap := range 20 {
		in := rng.Intn(2)
		balance := clone.records[tokens[in]].Balance.ToBig()
		amount := new(big.Int).Div(new(big.Int).Mul(balance, big.NewInt(1+rng.Int63n(100))), big.NewInt(1000))
		params := testutil.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: tokens[in], Amount: amount},
			TokenOut: tokens[1-in]}
		want, wantErr := testutil.LegacySim{IPoolSim: twin}.CalcAmountOut(params)
		got, gotErr := testutil.LegacySim{IPoolSim: clone}.CalcAmountOut(params)
		require.Equal(t, wantErr, gotErr, "swap %d", swap)
		if wantErr != nil {
			continue // a protocol limit, such as the cumulative max total in ratio: no swap
		}
		require.Zero(t, want.TokenAmountOut.Amount.Cmp(got.TokenAmountOut.Amount), "swap %d", swap)

		for _, s := range []*PoolSimulator{twin, clone} {
			testutil.LegacySim{IPoolSim: s}.UpdateBalance(testutil.UpdateBalanceParams{TokenAmountIn: params.TokenAmountIn,
				TokenAmountOut: *got.TokenAmountOut, Fee: *got.Fee, SwapInfo: got.SwapInfo})
		}
		require.Equal(t, twin, clone, "swap %d", swap)
		require.Equal(t, untouched, orig, "swap %d", swap)
	}
}

func BenchmarkCloneState(b *testing.B) {
	sim := newCloneTestSim(b)
	b.ReportAllocs()
	for b.Loop() {
		_ = sim.CloneState()
	}
}
