package efficientprop

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/goccy/go-json"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// loadFixturePool reads the entity.Pool fixture derived from the Ethereum desk fill rig's
// afterLanding case (relay-entry-with-print, block 26000001, wstETH/WETH listing 1) via
// os.ReadFile (never go:embed, respecting testdata/go.mod).
//
// Provenance:
//   - From the fill rig: the 0.25 wstETH fill (250000000000000000 -> 312468744624537600) and
//     the WETH custody (1000000000000 wei, from fill.debtAfter), plus the listing parameters
//     (block 26000001, timestamp 1792000060, creditMode 2, front, listing 1, tokens).
//   - From our Go port of PropAMMFront._ladder: the remaining bid and ask ladder points
//     (first sampled point, rung boundaries, and ladder tops).
//   - Synthetic test-only fields not in the rig: the wstETH reserve (100e18), gas figures
//     ([[171000,610501],[166000,187000]]), and the fixture pool address.
func loadFixturePool(t testing.TB) entity.Pool {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "pool_fixture.json"))
	require.NoError(t, err)
	var ep entity.Pool
	require.NoError(t, json.Unmarshal(b, &ep))
	return ep
}

func newFixtureSim(t testing.TB, staleCheck bool) *PoolSimulator {
	t.Helper()
	sim, err := NewPoolSimulator(pool.FactoryParams{
		EntityPool: loadFixturePool(t),
		Opts:       pool.FactoryOpts{StaleCheck: staleCheck},
	})
	require.NoError(t, err)
	return sim
}

// TestPoolSimulator_CalcAmountOut pins exact-in quotes on the entity.Pool fixture derived from
// the fill rig's case using testutil.TestCalcAmountOut: sampled sizes (including the fill rig's
// 0.25 wstETH fill and both ladder tops), an interior chord point on each side, and errors below
// the first point and past the top.
func TestPoolSimulator_CalcAmountOut(t *testing.T) {
	t.Parallel()
	sim := newFixtureSim(t, false)
	// Confirm chord interpolation is enabled on the pinned interior spans.
	assert.True(t, sim.curves[0].chord[4], "bid interior span [1e17, 25e16] uses chord")
	assert.True(t, sim.curves[1].chord[4], "ask interior span [1e17, 25e16] uses chord")

	testutil.TestCalcAmountOut(t, testutil.LegacySim{IPoolSim: sim}, map[int]map[int]map[string]string{
		0: { // wstETH -> WETH (bid, credit-routed)
			1: {
				"9999999999999":       "",                    // below first sampled point
				"10000000000000":      "12498749784981",      // exact first sampled point
				"175000000000000000":  "218728121237176300",  // interior floored chord (rung 0), shifted 16 input units
				"250000000000000000":  "312468744624537600",  // fill rig's 0.25 wstETH fill output
				"524340443063737851":  "655360000000000000",  // exact tier-0 rung boundary
				"1048707107345034191": "1310720000000000000", // exact top of ladder
				"1048707107345034192": "",                    // past top of ladder
			},
		},
		1: { // WETH -> wstETH (ask, inside custody)
			0: {
				"9999999999999":       "",                    // below first sampled point
				"10000000000000":      "7999000137608",       // exact first sampled point
				"175000000000000000":  "139982502408146972",  // interior floored chord (rung 0), shifted 16 input units
				"250000000000000000":  "199975003440209979",  // exact sampled size
				"327720959482790773":  "262144000000000000",  // exact tier-0 rung boundary
				"1310895637525848371": "1048576000000000000", // exact top of ladder
				"1310895637525848372": "",                    // past top of ladder
			},
		},
	})
}

// TestPoolSimulator_CalcAmountIn verifies exact-out inversion against testutil.TestCalcAmountIn
// on the entity.Pool fixture derived from the fill rig's case.
func TestPoolSimulator_CalcAmountIn(t *testing.T) {
	t.Parallel()
	testutil.TestCalcAmountIn(t, testutil.LegacySim{IPoolSim: newFixtureSim(t, false)})
}
