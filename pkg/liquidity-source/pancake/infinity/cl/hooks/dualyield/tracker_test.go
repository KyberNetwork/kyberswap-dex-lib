package dualyield

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/cl"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/pancake/infinity/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// The PoolManager holds no liquidity between swaps, so the tracker must take ticks from the vault's buckets on every
// path, including the tick refetch pool-service runs after a bootstrap.
func TestTracker_TicksComeFromBuckets(t *testing.T) {
	t.Parallel()
	type bucket struct{ TickLower, TickUpper, L *big.Int }
	rpc := testutil.NewMethodResponder(t, shared.CLPoolManagerABI, hookABI, vaultABI).
		Set("getLiquidity", new(big.Int)).
		Set("getSlot0", bignumber.NewBig10("79198089151347453841919259266"), big.NewInt(-8), uint32(0), uint32(1)).
		Set("poolVaultOf", common.HexToAddress("0xdAf183Aee6cD7123eE9AE6DE642f820Db2e060a9")).
		Set("globalInflowPaused", false).
		Set("buckets", []bucket{{big.NewInt(-16), big.NewInt(4), big.NewInt(1e18)}}).
		Set("totalShares", big.NewInt(1)).
		Set("inflowPaused", false).
		Set("yieldMoveGas", uint32(maxYieldMoveGas)).
		Set("deferredMask", new(big.Int))
	tracker := cl.NewPoolTracker(&cl.Config{ChainID: 56, DexID: "pancake-infinity-cl",
		CLPoolManagerAddress: "0xa0FfB9c1CE1Fe56963B0321B32E7A0302114058b"},
		testutil.NewMulticallStub(t, rpc.Respond).At(100, 1).Client(), nil)

	p, err := tracker.BootstrapPoolState(context.Background(), entity.Pool{
		Address:     "0xaa9f3a8807a34484c456ed157e5258ab6b9b4d371e77087172105a32e7f2bba8",
		Exchange:    "pancake-infinity-cl",
		Reserves:    entity.PoolReserves{"0", "0"},
		StaticExtra: `{"hsp":true,"fee":1,"tS":1,"hooks":"0x8be8c1ee2a0a401e89d681c4db05da60e49f2bac"}`,
	}, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	p, err = tracker.FetchPoolTicks(context.Background(), p)
	require.NoError(t, err)

	assert.Equal(t, valueobject.ExchangePancakeInfinityCLDualYield, p.Exchange)
	var extra cl.Extra
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	assert.Equal(t, "1000000000000000000", extra.Liquidity.String())
	require.Len(t, extra.Ticks, 2)
	assert.Equal(t, []int{-16, 4}, []int{extra.Ticks[0].Index, extra.Ticks[1].Index})
	assert.NotEqual(t, "0", p.Reserves[0])
	assert.NotContains(t, string(extra.HookExtra), `"p":true`)

	// A budget above what moveHeadroom covers would let the router return a gas limit that reverts.
	rpc.Set("yieldMoveGas", uint32(maxYieldMoveGas+1))
	p, err = tracker.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	assert.Contains(t, string(extra.HookExtra), `"p":true`)

	rpc.Set("yieldMoveGas", uint32(maxYieldMoveGas)).Set("deferredMask", big.NewInt(1))
	p, err = tracker.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(p.Extra), &extra))
	assert.Contains(t, string(extra.HookExtra), `"p":true`)
}
