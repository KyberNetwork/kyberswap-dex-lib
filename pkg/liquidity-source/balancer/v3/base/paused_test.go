package base_test

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/weighted"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// newWeightedPool is a 50/50 weighted pool of two 18-decimal tokens with the given reserve of each; reserves of 0
// mark it paused.
func newWeightedPool(t *testing.T, reserve string) pool.IPoolSimulator {
	t.Helper()
	balance := uint256.MustFromDecimal(reserve)
	e18, half := uint256.NewInt(1e18), uint256.NewInt(5e17)
	extra, err := json.Marshal(weighted.Extra{
		Extra: &shared.Extra{
			StaticSwapFeePercentage:    uint256.NewInt(3e15),
			AggregateSwapFeePercentage: uint256.NewInt(5e17),
			BalancesLiveScaled18:       []*uint256.Int{balance, balance},
			DecimalScalingFactors:      []*uint256.Int{uint256.NewInt(1), uint256.NewInt(1)},
			TokenRates:                 []*uint256.Int{e18, e18},
		},
		NormalizedWeights: []*uint256.Int{half, half},
	})
	require.NoError(t, err)
	sim, err := weighted.NewPoolSimulator(pool.FactoryParams{EntityPool: entity.Pool{
		Address:     "0x1111111111111111111111111111111111111111",
		Exchange:    "balancer-v3-weighted",
		Type:        weighted.DexType,
		Reserves:    entity.PoolReserves{reserve, reserve},
		Tokens:      []*entity.PoolToken{{Address: "0xa", Swappable: true}, {Address: "0xb", Swappable: true}},
		Extra:       string(extra),
		StaticExtra: "{}",
	}})
	require.NoError(t, err)
	return testutil.LegacySim{IPoolSim: sim}
}

// A paused pool fails every swap, exact in with ErrPoolIsPaused and exact out too, so it lists no tokens to swap; an
// active one lists the other token and quotes.
func TestCanSwapToIsEmptyWhilePaused(t *testing.T) {
	for _, tc := range []struct {
		reserve string
		paused  bool
	}{{"0", true}, {"1000000000000000000000", false}} {
		sim := newWeightedPool(t, tc.reserve)
		for _, pair := range [][2]string{{"0xa", "0xb"}, {"0xb", "0xa"}} {
			_, outErr := testutil.QuoteOut(sim, pool.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: pair[0], Amount: big.NewInt(1e15)}, TokenOut: pair[1]})
			_, inErr := sim.(pool.IPoolExactOutSimulator).CalcAmountIn(pool.CalcAmountInParams{
				TokenAmountOut: pool.TokenAmount{Token: pair[1], Amount: big.NewInt(1e15)}, TokenIn: pair[0]})
			if !tc.paused {
				require.NoError(t, outErr)
				require.NoError(t, inErr)
				require.Equal(t, []string{pair[1]}, sim.CanSwapTo(pair[0]))
				require.Equal(t, []string{pair[1]}, sim.CanSwapFrom(pair[0]))
				continue
			}
			require.ErrorIs(t, outErr, shared.ErrPoolIsPaused)
			require.Error(t, inErr)
			require.Empty(t, sim.CanSwapTo(pair[0]))
			require.Empty(t, sim.CanSwapFrom(pair[0]))
		}
	}
}
