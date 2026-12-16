package everlongflamm

import (
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// warnedKeys are what the tracker has said, once each, leaves pairs unrouted.
func warnedKeys(tr *PoolTracker) []any {
	var keys []any
	tr.warned.Range(func(k, _ any) bool {
		keys = append(keys, k)
		return true
	})
	return keys
}

// A hook whose code is of no known build is not routed, as no fill of it was measured, and the tracker says so once,
// with its code's hash, however often it refreshes the pool. Before, a Debug line said it at every refresh, so a new
// build's pools went dark unseen.
func TestAHookOfNoKnownBuildIsUnroutedAndSaidOnce(t *testing.T) {
	w, cfg := testWorld(), testConfig()
	unknown := common.HexToAddress("0xe3")
	w.hook(unknown, []byte{0x60, 0x01, 0x60, 0x02, 0x00}) // answers as a hook, its code of no family
	n, pools := listed(t, w, cfg)
	w.pools[common.HexToAddress(poolX)].hook = unknown
	tr := NewPoolTracker(cfg, n.client())
	p := pools[0]
	for range 3 {
		var err error
		p, err = refresh(tr, p)
		require.NoError(t, err)
		require.Empty(t, extraOf(t, p).Ladders)
	}
	require.Equal(t, []any{unknownBuild(unknown)}, warnedKeys(tr))
}

// A known build with no measured fill for the chain, a live venue's kind and a side is not routed there, and the
// tracker says so once a build, kind and side. On Ethereum the test hook's build has cells for Morpho Blue (0) and no
// second-fill charge: neither side of its hook pair is routed.
func TestAKnownBuildWithNoMeasuredFillIsUnroutedAndSaidOnce(t *testing.T) {
	w, cfg := testWorld(), testConfig()
	cfg.ChainID = valueobject.ChainIDEthereum
	n, pools := listed(t, w, cfg)
	tr := NewPoolTracker(cfg, n.client())
	p := pools[0]
	for range 3 {
		var err error
		p, err = refresh(tr, p)
		require.NoError(t, err)
		require.Empty(t, extraOf(t, p).Ladders)
	}
	family := strings.ToLower(testHookFamily)
	require.ElementsMatch(t, []any{unmeasuredKind{family, 0, true}, unmeasuredKind{family, 0, false}}, warnedKeys(tr))
}

// Pending tables start empty once every known build is measured; cellsOf and secondOf ignore non-positive pending
// entries and return measured positive entries.
func TestPendingTablesSkipNonPositiveGas(t *testing.T) {
	require.Empty(t, pendingFamilies)
	require.Empty(t, pendingCells)
	require.Empty(t, pendingSecondFills)

	const fam = "0x1111111111111111111111111111111111111111111111111111111111111111"
	savedCells, savedSeconds := pendingCells, pendingSecondFills
	t.Cleanup(func() {
		pendingCells = savedCells
		pendingSecondFills = savedSeconds
	})

	pendingCells = []gasCell{
		{fam, valueobject.ChainIDEthereum, 0, true, 0, -1},
		{fam, valueobject.ChainIDEthereum, 0, true, pathOut, 0},
	}
	pendingSecondFills = []gasSecondFill{
		{fam, valueobject.ChainIDEthereum, 0, true, -1},
	}
	require.Empty(t, cellsOf(fam, valueobject.ChainIDEthereum, 0, true))
	_, ok := secondOf(fam, valueobject.ChainIDEthereum, 0, true)
	require.False(t, ok)

	pendingCells[0].gas = 123_000
	pendingSecondFills[0].gas = 95_000
	require.Equal(t, []Cell{{Path: 0, Gas: 123_000}}, cellsOf(fam, valueobject.ChainIDEthereum, 0, true))
	sec, ok := secondOf(fam, valueobject.ChainIDEthereum, 0, true)
	require.True(t, ok)
	require.Equal(t, int64(95_000), sec)
}
