package stable

import (
	"math/rand"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/shared"
)

// The invariant cached for the pool's balances quotes the same as solving it: for those balances, for others
// (which solve as before), and for balances whose invariant fails.
func TestInvariantCacheMatchesSolving(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	amp := uint256.NewInt(5000000)
	for _, bals := range [][]uint64{{694069210892948295, 2124492373418339554}, {1, 1e18}, {0, 0}} {
		balances := []*uint256.Int{uint256.NewInt(bals[0]), uint256.NewInt(bals[1])}
		cached := &PoolSimulator{currentAmp: amp}
		cached.cacheInvariant(balances)
		require.NotNil(t, cached.invariant)
		plain := &PoolSimulator{currentAmp: amp}
		for range 200 {
			quoted := balances
			if rng.Intn(3) == 0 { // other balances miss the cache
				quoted = []*uint256.Int{new(uint256.Int).AddUint64(balances[0], uint64(rng.Intn(1000))), balances[1]}
			}
			amount := uint256.NewInt(rng.Uint64() >> uint(rng.Intn(60)))
			for _, kind := range []shared.SwapKind{shared.ExactIn, shared.ExactOut} {
				param := shared.PoolSwapParams{Kind: kind, AmountGivenScaled18: amount,
					BalancesScaled18: quoted, IndexIn: 0, IndexOut: 1}
				want, wantErr := plain.OnSwap(param)
				got, gotErr := cached.OnSwap(param)
				require.Equal(t, wantErr, gotErr)
				require.Equal(t, want, got)
			}
		}
	}
}
