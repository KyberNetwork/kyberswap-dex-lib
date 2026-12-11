package lazy

import (
	"context"
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/require"

	dexT1 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/fluid/dex-t1"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The batch consumer may hand applyResult an aggregate's Solidity block.number (the L1 height on
// Arbitrum). With constants uncached the closure must rerun the whole refresh at a fresh RPC head,
// never pin follow-up reads to the passed height. Without the fix the second aggregate is pinned to
// the passed L1 height and no RPC head is read, so this fails.
func TestLazyApplyResultRerunsUncachedRefreshAtRPCHead(t *testing.T) {
	t.Parallel()
	const head = "0x1fb95771"
	tracker, mock := newMockTracker(t, head)

	_, applyResult, err := tracker.LazyNewPoolState(context.Background(), uncachedTestPool(), pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	l1Height := big.NewInt(26604321) // Solidity block.number on Arbitrum, not an L2 RPC height
	_, err = applyResult(l1Height)
	require.Error(t, err) // the mock refuses call data; this test pins the block tags, not decoding
	mock.mu.Lock()
	defer mock.mu.Unlock()
	require.Positive(t, mock.n, "uncached applyResult must read the RPC head")
	require.NotEmpty(t, mock.tags)
	for _, tag := range mock.tags {
		require.Equal(t, head, tag, "follow-up reads must never use the passed Solidity height")
	}
}

// With constants cached the closure builds from the batch results at the passed batch height: no
// extra RPC round trip (the threshold read comes after Build, which fails closed on empty batch
// data here). This pins the one-round-trip steady state.
func TestLazyApplyResultCachedConstantsAddsNoRoundTrip(t *testing.T) {
	t.Parallel()
	tracker, mock := newMockTracker(t, "0x1fb95771")
	p := uncachedTestPool()
	se := dexT1.StaticExtra{
		DexReservesResolver: "0x05Bd8269A20C472b148246De20E6852091BF16Ff",
		Constants:           &dexT1.PoolConstants{Liquidity: "0x52aa899454998be5b000ad077a46bbe360f4e497"},
	}
	b, err := json.Marshal(&se)
	require.NoError(t, err)
	p.StaticExtra = string(b)

	_, applyResult, err := tracker.LazyNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	_, err = applyResult(big.NewInt(532114665))
	require.ErrorIs(t, err, dexT1.ErrChainStateIncomplete) // batch data was never filled
	mock.mu.Lock()
	defer mock.mu.Unlock()
	require.Zero(t, mock.n)
	require.Empty(t, mock.tags)
}