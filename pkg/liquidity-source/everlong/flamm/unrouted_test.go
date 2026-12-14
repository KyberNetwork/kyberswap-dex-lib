package everlongflamm

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"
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

// The new generation's EverlongHook build is known by its code and routes nothing until its fills are measured: it is
// a default family of the everlong shape and of no measured build, it has no cell and no second-fill charge on any
// chain, kind or side, and its plan holds every path of each side on each kind each chain routes, not measured. A
// figure set in the plan is a cell, as the generator's would be in the table.
func TestThePendingBuildRoutesNothingUntilItsCellsAreMeasured(t *testing.T) {
	require.Len(t, pendingFamilies, 1)
	f := pendingFamilies[0]
	require.Equal(t, everlongHook1214, f.CodeHash)
	require.Contains(t, defaultHookFamilies, f)
	require.Equal(t, shapeEverlong, f.Shape)
	require.False(t, slices.ContainsFunc(gasFamilies, func(g HookFamily) bool {
		return strings.EqualFold(g.CodeHash, f.CodeHash)
	}), "no measured build")
	keys := 0
	for chain, kinds := range chainKinds {
		for _, kind := range kinds {
			keys++
			for _, sale := range []bool{true, false} {
				require.Empty(t, cellsOf(f.CodeHash, chain, kind, sale), "chain %d kind %d sale %v", chain, kind, sale)
				_, ok := secondOf(f.CodeHash, chain, kind, sale)
				require.False(t, ok, "chain %d kind %d sale %v", chain, kind, sale)
			}
		}
	}
	require.Len(t, pendingCells, keys*len(pendingPaths))
	require.Len(t, pendingSecondFills, 2*keys)
	for _, c := range pendingCells {
		require.Equal(t, gasNotMeasured, c.gas, "%+v", c)
	}
	for _, s := range pendingSecondFills {
		require.Equal(t, gasNotMeasured, s.gas, "%+v", s)
	}

	saved := pendingCells[0]
	t.Cleanup(func() { pendingCells[0] = saved })
	pendingCells[0].gas = 123_000
	require.Equal(t, []Cell{{Path: saved.path, Gas: 123_000}},
		cellsOf(saved.family, saved.chain, saved.kind, saved.sale))
}

// The pending build's hash is its build's, as familyOf reads a deployed hook: the runtime code with its immutable
// words zeroed, whatever they hold. Skipped unless EVERLONG_HOOK_ARTIFACT names the build's deploy-profile artifact
// (out-deploy/EverlongHook.sol/EverlongHook.json), whose immutables solc leaves zero.
func TestThePendingHookFamilyIsItsBuilds(t *testing.T) {
	path := os.Getenv("EVERLONG_HOOK_ARTIFACT")
	if path == "" {
		t.Skip("EVERLONG_HOOK_ARTIFACT is not set")
	}
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var art struct {
		DeployedBytecode struct {
			Object              string `json:"object"`
			ImmutableReferences map[string][]struct {
				Start  int `json:"start"`
				Length int `json:"length"`
			} `json:"immutableReferences"`
		} `json:"deployedBytecode"`
	}
	require.NoError(t, json.Unmarshal(raw, &art))
	code := common.FromHex(art.DeployedBytecode.Object)
	var ranges [][2]int
	for _, refs := range art.DeployedBytecode.ImmutableReferences {
		for _, r := range refs {
			ranges = append(ranges, [2]int{r.Start, r.Length})
		}
	}
	slices.SortFunc(ranges, func(a, b [2]int) int { return a[0] - b[0] })
	require.Equal(t, everlongHook1214Immutables, ranges)
	at := familyOf(defaultHookFamilies, code)
	require.GreaterOrEqual(t, at, 0)
	require.Equal(t, everlongHook1214, defaultHookFamilies[at].CodeHash)
	deployed := slices.Clone(code)
	for _, r := range ranges {
		for k := range r[1] {
			deployed[r[0]+k] = 0xab
		}
	}
	require.Equal(t, at, familyOf(defaultHookFamilies, deployed), "a deployed hook's immutables leave its family")
}
