package ladder

import (
	"math/big"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

func u(b *big.Int) *uint256.Int { return uint256.MustFromBig(b) }

func u256s(vs ...int64) []*uint256.Int {
	out := make([]*uint256.Int, len(vs))
	for i, v := range vs {
		out[i] = uint256.NewInt(uint64(v))
	}
	return out
}

// TestEstimateNearCapacityAmount_Found uses liquidcoreUSDCkHYPELadder (block
// 41125109, reserve1=260569475582118373524 at capture time) as the
// "previous cycle" and checks that a later cycle's smaller reserve1
// produces a proportionally scaled-down estimate rather than reserve0's
// unrelated scale.
func TestEstimateNearCapacityAmount_Found(t *testing.T) {
	t.Parallel()

	prevReserve1 := big.NewInt(0)
	prevReserve1.SetString("260569475582118373524", 10)
	currentReserve1 := big.NewInt(0)
	currentReserve1.SetString("183804153372913102996", 10)

	got := EstimateNearCapacityAmountU256(liquidcoreUSDCkHYPELadder, u(prevReserve1), u(currentReserve1))
	if assert.NotNil(t, got) {
		// previous near-cap point was liquidcoreUSDCkHYPELadder's amountIn
		// at 17615352630 (the first point where DepletionAmountIn sees the
		// marginal rate drop to rateDropFraction of the best rate seen);
		// scaled by currentReserve1/prevReserve1 (~0.7054).
		wantRatio := 183804153372913102996.0 / 260569475582118373524.0
		wantAmount := 17615352630.0 * wantRatio
		gotF := got.Float64()
		assert.InEpsilonf(t, wantAmount, gotF, 1e-6, "got %v want ~%v", got, wantAmount)
	}
}

// TestEstimateNearCapacityAmount_NotFound guards the fallback path: a
// ladder whose marginal rate only ever declines gently (ordinary slippage,
// never a real depletion cliff) has nothing useful to guide from, so callers
// should fall back to their default reserve-based basis.
func TestEstimateNearCapacityAmount_NotFound(t *testing.T) {
	t.Parallel()

	farFromDepleted := []Point{
		{1000, 10},
		{2000, 19.9},
		{3000, 29.7},
	}
	prevReserve1 := big.NewInt(1_000_000)
	currentReserve1 := big.NewInt(900_000)

	got := EstimateNearCapacityAmountU256(farFromDepleted, u(prevReserve1), u(currentReserve1))
	assert.Nil(t, got)
}

func TestEstimateNearCapacityAmount_NilInputs(t *testing.T) {
	t.Parallel()

	assert.Nil(t, EstimateNearCapacityAmountU256(liquidcoreUSDCkHYPELadder, nil, uint256.NewInt(1)))
	assert.Nil(t, EstimateNearCapacityAmountU256(liquidcoreUSDCkHYPELadder, uint256.NewInt(1), nil))
	assert.Nil(t, EstimateNearCapacityAmountU256(liquidcoreUSDCkHYPELadder, uint256.NewInt(0), uint256.NewInt(1)))
}

// TestEstimateFarthestProbedAmount checks that it projects the previous
// ladder's own last point (not its depletion point) by the output-reserve
// ratio, and returns nil for an empty ladder.
func TestEstimateFarthestProbedAmount(t *testing.T) {
	t.Parallel()

	prevReserve1 := big.NewInt(100)
	currentReserve1 := big.NewInt(1000) // 10x growth

	prevLadder := []Point{{100, 20}, {200, 38}, {5000, 97}}
	got := EstimateFarthestProbedAmountU256(prevLadder, u(prevReserve1), u(currentReserve1))
	if assert.NotNil(t, got) {
		// last point's amountIn (5000) scaled by the 10x reserve ratio.
		assert.Equal(t, uint64(50_000), got.Uint64())
	}

	assert.Nil(t, EstimateFarthestProbedAmountU256(nil, u(prevReserve1), u(currentReserve1)))
	assert.Nil(t, EstimateFarthestProbedAmountU256(prevLadder, nil, u(currentReserve1)))
}

// TestBuildSamplePointsFrom checks that the grid it produces is anchored so
// its top point lands at nearCapacityAmount (the sampleBpsMax point),
// matching BuildSamplePointsNU256's own shape.
func TestBuildSamplePointsFrom(t *testing.T) {
	t.Parallel()

	nearCap := big.NewInt(20_000_000_000)
	got, err := BuildSamplePointsFromU256(u(nearCap), SampleSize)
	require.NoError(t, err)
	if assert.NotEmpty(t, got) {
		last := got[len(got)-1]
		// last point should be very close to nearCap itself (bps=9900 is
		// the final, exact-pinned entry in dgeoBps).
		assert.InEpsilon(t, 20_000_000_000.0, float64(last.Uint64()), 1e-6)
	}

	for _, in := range []*uint256.Int{nil, new(uint256.Int)} {
		got, _ := BuildSamplePointsFromU256(in, SampleSize)
		assert.Nil(t, got)
	}
}

// TestSamplePoints_GuidedByPreviousLadder checks that SamplePoints prefers
// the previous cycle's ladder (via EstimateNearCapacityAmount) over the raw
// input-side reserve once a previous state is available, and falls back to
// a decimals-anchored sweep on the very first probe (no previous state
// yet) regardless of the input-side reserve. Any ladder-quoted pool tracker
// (liquidcore, caliberprop, ...) can rely on this shared behavior instead of
// reimplementing it.
func TestSamplePoints_GuidedByPreviousLadder(t *testing.T) {
	t.Parallel()

	// A previous ladder for direction 0 (token0->token1) whose marginal
	// rate of return clearly drops (DepletionAmountIn flags it at
	// amountIn=300, where the cumulative drop from the best rate (0.2, at
	// amountIn=100) first reaches rateDropFraction: 0.16/0.2 = 0.8), but
	// which was still actually successfully probed all the way out to 5000
	// (its last point) despite the flattened rate after 300.
	prevLadder0 := []Point{
		{100, 20}, {200, 38}, {300, 54}, {400, 68}, {500, 96}, {5000, 97},
	}
	extra, err := json.Marshal(Extra{Ladders: [2][]Point{prevLadder0, nil}})
	assert.NoError(t, err)

	t.Run("first probe: no previous state, sweeps by decimals regardless of input reserve", func(t *testing.T) {
		t.Parallel()
		p := entity.Pool{
			Tokens: []*entity.PoolToken{{Decimals: 6}, {Decimals: 18}},
		} // Extra empty, Reserves empty
		points, err := SamplePointsU256(p, 0, uint256.NewInt(1_000_000), uint256.NewInt(100))
		require.NoError(t, err)
		assert.NotEmpty(t, points)
		// grid is anchored on token0's decimals (6), not the input reserve
		// (1_000_000) or the tiny prevLadder scale.
		want := BuildDecimalsSweepU256(6)
		assert.Equal(t, want, points)
	})

	t.Run("first probe: zero input reserve still sweeps by decimals", func(t *testing.T) {
		t.Parallel()
		p := entity.Pool{
			Tokens: []*entity.PoolToken{{Decimals: 18}, {Decimals: 6}},
		}
		points, err := SamplePointsU256(p, 0, uint256.NewInt(0), uint256.NewInt(1000))
		require.NoError(t, err)
		assert.NotEmpty(t, points)
		assert.Equal(t, BuildDecimalsSweepU256(18), points)
	})

	t.Run("subsequent probe: guided by previous ladder, scaled by reserve1 change", func(t *testing.T) {
		t.Parallel()
		p := entity.Pool{
			Extra:    string(extra),
			Reserves: entity.PoolReserves{"999999", "100"}, // prev reserve0 unused here, prev reserve1=100
		}
		// current reserve1 has grown 10x since the previous cycle; current
		// input reserve0 is huge and unbalanced (would badly overstate the
		// tradeable range if used directly).
		points, err := SamplePointsU256(p, 0, uint256.NewInt(1_000_000_000), uint256.NewInt(1000))
		require.NoError(t, err)
		assert.NotEmpty(t, points)
		last := points[len(points)-1]
		// EstimateFarthestProbedAmount wins here: prevLadder0's own last
		// point (5000) scaled by the reserve1 ratio (1000/100=10) = 50000,
		// past the near-cap-based growth canaries (3000*4=12000) but still
		// nowhere near the unbalanced 1_000_000_000 input reserve -- the
		// pool stays quotable out to its full previously-probed extent even
		// though the dense/accurate part of the grid stops much earlier.
		assert.Equal(t, uint64(50_000), last.Uint64())
	})
}

// TestWithGrowthCanaries guards the fix for a one-way ratchet:
// DepletionAmountIn's rate-drop signal alone can't distinguish a genuine
// depletion cliff from a plain constant-product pool's ordinary curvature
// (a coarse geometric grid's last segment crosses a large relative rate
// drop purely from that curvature), so once a guided range undershoots the
// real capacity, the next cycle's rescaled grid re-triggers the same false
// "depletion" call and the range keeps shrinking with no way back. Canaries
// scaled off the current ceiling -- not the raw reserve -- ride along in
// the same probe batch and give DepletionAmountIn a chance to see past that
// ceiling every cycle, so a range that undershot has a path to recover.
func TestWithGrowthCanaries(t *testing.T) {
	t.Parallel()

	t.Run("appends canaries scaled off nearCap, not the raw reserve", func(t *testing.T) {
		t.Parallel()
		nearCap := big.NewInt(1000)
		reserve := big.NewInt(1_000_000_000) // far larger than any canary should reach
		got, err := withGrowthCanariesU256(u256s(500, 1000), u(nearCap), u(reserve))
		require.NoError(t, err)
		want := []int64{500, 1000, 2000, 4000} // nearCap*2, nearCap*4 appended
		if assert.Len(t, got, len(want)) {
			for i, w := range want {
				assert.Equal(t, uint64(w), got[i].Uint64())
			}
		}
	})

	t.Run("clamps canaries at the raw reserve and dedupes", func(t *testing.T) {
		t.Parallel()
		nearCap := big.NewInt(600_000) // *2 and *4 both exceed reserve below
		reserve := big.NewInt(1_000_000)
		got, err := withGrowthCanariesU256(u256s(300_000), u(nearCap), u(reserve))
		require.NoError(t, err)
		want := []int64{300_000, 1_000_000} // both canaries clamp to reserve and dedupe into one
		if assert.Len(t, got, len(want)) {
			for i, w := range want {
				assert.Equal(t, uint64(w), got[i].Uint64())
			}
		}
	})
}

// A direction with no quote can deliver none of its output token, so that
// token's reserve must not count as liquidity; the quoted side keeps its
// balance so next cycle's sampling still scales off it.
func TestZeroUnquotedReserves(t *testing.T) {
	t.Parallel()

	quoted := []Point{{1, 2}}
	assert.Equal(t, entity.PoolReserves{"10", "20"},
		ZeroUnquotedReserves(entity.PoolReserves{"10", "20"}, [2][]Point{quoted, quoted}))
	assert.Equal(t, entity.PoolReserves{"10", "0"},
		ZeroUnquotedReserves(entity.PoolReserves{"10", "20"}, [2][]Point{nil, quoted}),
		"no 0->1 quote: token1 unobtainable")
	assert.Equal(t, entity.PoolReserves{"0", "20"},
		ZeroUnquotedReserves(entity.PoolReserves{"10", "20"}, [2][]Point{quoted, nil}),
		"no 1->0 quote: token0 unobtainable")
	assert.Equal(t, entity.PoolReserves{"0", "0"},
		ZeroUnquotedReserves(entity.PoolReserves{"10", "20"}, [2][]Point{}))
}

// refreshNoKnee runs n refreshes of direction 0 (18 decimals) through
// SamplePoints -> quote -> CollectLadder and returns each ladder's top
// amountIn in whole tokens. No refresh may probe more than 3 points past the sweep.
func refreshNoKnee(t *testing.T, n int, quote func(in *big.Int) *big.Int) []float64 {
	p := entity.Pool{
		Tokens:   []*entity.PoolToken{{Decimals: 18}, {Decimals: 6}},
		Reserves: entity.PoolReserves{"0", "1"},
	}
	maxProbes := len(BuildDecimalsSweepU256(18)) + 3
	tops := make([]float64, 0, n)
	for range n {
		// A small input reserve must not cap a sell's growth.
		points, err := SamplePointsU256(p, 0, uint256.NewInt(1e18), uint256.NewInt(1))
		require.NoError(t, err)
		assert.LessOrEqual(t, len(points), maxProbes)
		outs := make([]*uint256.Int, len(points))
		for i, pt := range points {
			outs[i] = u(quote(pt.ToBig()))
		}
		l := CollectLadderU256(points, outs)
		_, knee := DepletionAmountIn(l)
		assert.False(t, knee, "linear venue must stay on the no-knee path")
		extra, err := json.Marshal(Extra{Ladders: [2][]Point{l, nil}})
		assert.NoError(t, err)
		p.Extra = string(extra)
		tops = append(tops, l[len(l)-1].AmountIn()/1e18)
	}
	return tops
}

// A venue that quotes linearly until it runs out of inventory never shows a
// knee. The sweep alone tops at 32,768 tokens; the ladder must grow past it
// (4x per refresh) and stop at the last amount that quoted, never past the revert.
func TestSamplePoints_NoKneeGrowsUntilRevert(t *testing.T) {
	t.Parallel()
	limit := new(big.Int).Mul(big.NewInt(645_000), big.NewInt(1e18))
	tops := refreshNoKnee(t, 6, func(in *big.Int) *big.Int {
		if in.Cmp(limit) > 0 {
			return nil // venue reverts: inventory exhausted
		}
		return new(big.Int).Div(in, big.NewInt(1e12))
	})
	assert.InDeltaSlice(t, []float64{32_768, 131_072, 524_288, 524_288, 524_288, 524_288}, tops, 1e-6)
}

// A venue that never reverts must stay bounded: growth stops at the sweep top
// * 32^noKneeGrowthSteps (2^30 tokens at 18 decimals) however many refreshes run.
func TestSamplePoints_NoKneeNeverRevertsStaysBounded(t *testing.T) {
	t.Parallel()
	tops := refreshNoKnee(t, 20, func(in *big.Int) *big.Int { return new(big.Int).Set(in) })
	for _, top := range tops {
		assert.LessOrEqual(t, top, float64(1<<30))
	}
	assert.InDelta(t, float64(1<<30), tops[len(tops)-1], 1e-6)
}
