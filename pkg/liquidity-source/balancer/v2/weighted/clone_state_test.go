package weighted

import (
	"math/big"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/stable"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// TestCloneStateIsIndependent checks that UpdateState on a clone changes neither the original's reserves
// nor the totals. Both are slices UpdateState writes by index.
func TestCloneStateIsIndependent(t *testing.T) {
	t.Parallel()
	orig := &PoolSimulator{
		totalAmountsIn: []*uint256.Int{uint256.NewInt(10), uint256.NewInt(20)},
		basePools:      map[string]shared.IBasePool{},
	}
	orig.Info = pool.SimInfo{Address: "parent", Tokens: []string{"0xaaa", "0xbbb"},
		Reserves: u256s(big.NewInt(1000), big.NewInt(2000))}

	c := orig.CloneState().(*PoolSimulator)
	c.updateBalance("0xaaa", "0xbbb", uint256.NewInt(10), uint256.NewInt(20))

	require.Equal(t, big.NewInt(1000).Cmp(orig.Info.Reserves[0].ToBig()), 0, "original reserve 0 changed")
	require.Equal(t, big.NewInt(2000).Cmp(orig.Info.Reserves[1].ToBig()), 0, "original reserve 1 changed")
	require.Equal(t, uint64(10), orig.totalAmountsIn[0].Uint64(), "original total 0 changed")
	require.Equal(t, uint64(20), orig.totalAmountsIn[1].Uint64(), "original total 1 changed")
	require.Equal(t, big.NewInt(1010).Cmp(c.Info.Reserves[0].ToBig()), 0, "clone reserve 0 not updated")
}

// stableBasePool is a stable pool used as a base pool.
type stableBasePool struct {
	*stable.PoolSimulator
}

// An exact-out quote has no SwapInfo, and a base pool gets none for its hop: both must still move the reserves, or
// the next swap is quoted on the state before this one.
func TestUpdateState_WithoutSwapInfo(t *testing.T) {
	t.Parallel()
	newInfo := func(address string) pool.SimInfo {
		return pool.SimInfo{Address: address, Tokens: []string{"0xaaa", "0xbbb"},
			Reserves: u256s(big.NewInt(1000), big.NewInt(2000))}
	}
	params := pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: "0xaaa", Amount: *uint256.NewInt(10)},
		TokenAmountOut: pool.TokenAmt{Token: "0xbbb", Amount: *uint256.NewInt(20)},
	}
	want := u256s(big.NewInt(1010), big.NewInt(1980))

	base := &stableBasePool{&stable.PoolSimulator{Sim: pool.Sim{Info: newInfo("stable")}}}
	sim := &PoolSimulator{
		totalAmountsIn: []*uint256.Int{new(uint256.Int), new(uint256.Int)},
		basePools:      map[string]shared.IBasePool{"stable": base},
	}
	sim.Info = newInfo("parent")

	sim.UpdateState(params)
	require.Equal(t, want, sim.Info.Reserves)
	require.Equal(t, u256s(big.NewInt(1000), big.NewInt(2000)), base.Info.Reserves)

	params.SwapInfo = shared.SwapInfo{Hops: []shared.Hop{{Pool: "stable", TokenIn: "0xaaa", TokenOut: "0xbbb",
		AmountIn: uint256.NewInt(10), AmountOut: uint256.NewInt(20)}}}
	sim.UpdateState(params)
	require.Equal(t, want, base.Info.Reserves)
}

// TestCloneStateStableBasePoolIsIndependent checks that a clone's UpdateState does not write into the
// original's stable base pool.
func TestCloneStateStableBasePoolIsIndependent(t *testing.T) {
	t.Parallel()
	stablePool := &stableBasePool{&stable.PoolSimulator{Sim: pool.Sim{Info: pool.SimInfo{Address: "stable",
		Tokens: []string{"0xaaa", "0xbbb"}, Reserves: u256s(big.NewInt(1000), big.NewInt(2000))}}}}
	orig := &PoolSimulator{
		basePools: map[string]shared.IBasePool{"stable": stablePool},
	}
	orig.Info = pool.SimInfo{Address: "parent", Tokens: []string{"0xaaa", "0xbbb"},
		Reserves: u256s(big.NewInt(1000), big.NewInt(2000))}

	c := orig.CloneState()
	if c != nil {
		c.UpdateState(pool.UpdateStateParams{
			TokenAmountIn:  pool.TokenAmt{Token: "0xaaa", Amount: *uint256.NewInt(10)},
			TokenAmountOut: pool.TokenAmt{Token: "0xbbb", Amount: *uint256.NewInt(20)},
			SwapInfo: shared.SwapInfo{Hops: []shared.Hop{{
				Pool: "stable", TokenIn: "0xaaa", TokenOut: "0xbbb",
				AmountIn: uint256.NewInt(10), AmountOut: uint256.NewInt(20),
			}}},
		})
	}

	require.Equal(t, big.NewInt(1000).Cmp(stablePool.Info.Reserves[0].ToBig()), 0, "original stable reserve 0 changed")
	require.Equal(t, big.NewInt(2000).Cmp(stablePool.Info.Reserves[1].ToBig()), 0, "original stable reserve 1 changed")
}

// noCloneBasePool returns nil from CloneState, like pool.Pool. Stable now clones, so this type
// exercises the path where the weighted clone must refuse instead of sharing the base pool.
type noCloneBasePool struct {
	*stableBasePool
}

func (b *noCloneBasePool) CloneState() pool.IPoolSim { return nil }

// TestCloneStateNoCloneBasePoolRefuses checks that a weighted pool does not clone when a base pool cannot
// clone. A shared base pool would let the clone's UpdateState write into the original.
func TestCloneStateNoCloneBasePoolRefuses(t *testing.T) {
	t.Parallel()
	base := &noCloneBasePool{&stableBasePool{&stable.PoolSimulator{Sim: pool.Sim{Info: pool.SimInfo{Address: "stable",
		Tokens: []string{"0xaaa", "0xbbb"}, Reserves: u256s(big.NewInt(1000), big.NewInt(2000))}}}}}
	orig := &PoolSimulator{
		basePools: map[string]shared.IBasePool{"stable": base},
	}
	orig.Info = pool.SimInfo{Address: "parent", Tokens: []string{"0xaaa", "0xbbb"},
		Reserves: u256s(big.NewInt(1000), big.NewInt(2000))}

	require.Nil(t, orig.CloneState(), "clone must refuse when a base pool cannot clone")
	require.Equal(t, big.NewInt(1000).Cmp(base.Info.Reserves[0].ToBig()), 0, "base reserve 0 changed")
	require.Equal(t, big.NewInt(2000).Cmp(base.Info.Reserves[1].ToBig()), 0, "base reserve 1 changed")
}
