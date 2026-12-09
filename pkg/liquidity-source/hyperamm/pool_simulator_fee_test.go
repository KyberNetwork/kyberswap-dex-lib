package hyperamm

import (
	"math/big"
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	poolpkg "github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// newRealPoolSimulator builds a simulator from the real USDC/WHYPE pool snapshot
// captured atomically at HyperEVM block 53410685 (state + fee grid + router quotes
// in one Multicall3 aggregate3). The fixture timestamp is historical, so it is
// loaded in indexing mode (StaleCheck=false).
func newRealPoolSimulator(t *testing.T) *PoolSimulator {
	t.Helper()
	b, err := os.ReadFile("testdata/pool.json")
	require.NoError(t, err)
	var ep entity.Pool
	require.NoError(t, json.Unmarshal(b, &ep))
	sim, err := NewPoolSimulator(poolpkg.FactoryParams{EntityPool: ep})
	require.NoError(t, err)
	return sim
}

// TestPoolSimulator_CalcAmountOut_RealFixture pins quotes against the real pool.
// Expected outputs at 1/10/29 USDC and 0.01/0.76/0.78 WHYPE are wei-exact matches
// of HyperAMMSwapRouter.previewLiquidityQuote at the same block. 0.1/0.2/0.5 WHYPE
// sit between fee samples: the upward-rounded chord (odd values rounded up to the
// chain's 2-bps steps) under-quotes by 1181 wei at 0.1 and 17102 wei at 0.5
// (conservative) where the old amount-0 fee over-quoted ~176 bps.
// Amounts past the available liquidity must error, mirroring the on-chain
// InsufficientHedgeCapacity (30/31 USDC) and InsufficientLiquidity (49+ USDC,
// 0.8+ WHYPE) reverts.
func TestPoolSimulator_CalcAmountOut_RealFixture(t *testing.T) {
	t.Parallel()
	ps := newRealPoolSimulator(t)

	testutil.TestCalcAmountOut(t, ps, map[int]map[int]map[string]string{
		0: {1: {
			"1000000":     "16890986845274127",  // 1 USDC, chain-exact (fee 6)
			"2000000":     "33781973690548255",  // 2 USDC, flat base fee
			"10000000":    "168876167604462834", // 10 USDC, chain-exact (fee 8)
			"15000000":    "253314251406694251", // 15 USDC, flat 8-bps plateau
			"29000000":    "488277241649104438", // 29 USDC, chain-exact (interpolated fee 38)
			"30000000":    ErrInsufficientReserve.Error(),
			"31000000":    ErrInsufficientReserve.Error(),
			"49000000":    ErrInsufficientReserve.Error(),
			"50000000":    ErrInsufficientReserve.Error(),
			"1000000000":  ErrInsufficientReserve.Error(),
			"10000000000": ErrInsufficientReserve.Error(),
		}},
		1: {0: {
			"10000000000000000":     "591117",   // 0.01 WHYPE, chain-exact (fee 8)
			"100000000000000000":    "5908809",  // 0.1 WHYPE, chain 5909990 (−1181 wei, even-rounded fee 12 vs 10)
			"200000000000000000":    "11808183", // 0.2 WHYPE, even-rounded fee 20 vs plain chord 19
			"490000000000000000":    "28480949",
			"500000000000000000":    "29027968", // 0.5 WHYPE, chain 29045070 (−17102 wei, even-rounded fee 190 vs 184)
			"760000000000000000":    "44053341", // 0.76 WHYPE, chain-exact (fee cap 206)
			"780000000000000000":    "45212639", // 0.78 WHYPE, chain-exact
			"800000000000000000":    ErrInsufficientReserve.Error(),
			"1000000000000000000":   ErrInsufficientReserve.Error(),
			"10000000000000000000":  ErrInsufficientReserve.Error(),
			"100000000000000000000": ErrInsufficientReserve.Error(),
		}},
	})
}

func TestPoolSimulator_feeFor(t *testing.T) {
	t.Parallel()
	ps := newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		30, 40,
		"10000000000000000000000", "20000000000000",
		false,
	)

	// No curve tracked → refuse, never fall back to the amount-0 reference fee.
	ps.FeeSamples[0], ps.FeeSamples[1] = nil, nil
	_, err := ps.feeFor(0, uint256.NewInt(12345))
	assert.ErrorIs(t, err, ErrFeeCurveIncomplete)
	_, err = ps.feeFor(1, uint256.NewInt(12345))
	assert.ErrorIs(t, err, ErrFeeCurveIncomplete)

	ps.FeeSamples[0] = []FeeSample{
		{Amount: uint256.NewInt(0), FeeBps: 6},
		{Amount: uint256.NewInt(1000), FeeBps: 10},
		{Amount: uint256.NewInt(2000), FeeBps: 20},
	}
	for amt, want := range map[uint64]uint64{
		0:    6,  // first sample
		1:    8,  // 6 + ceil(4*1/1000) = 7, odd → next even 8
		500:  8,  // 6 + ceil(4*500/1000)
		999:  10, // 6 + ceil(4*999/1000)
		1000: 10, // exact knot
		1500: 16, // 10 + ceil(10*500/1000) = 15, odd → 16; upper knot NOT on a plateau → chord
		2000: 20, // last knot
		9999: 20, // clamped above the last sample
	} {
		got, err := ps.feeFor(0, uint256.NewInt(amt))
		require.NoError(t, err)
		assert.Equal(t, want, got, "amount %d", amt)
	}

	// Decreasing curve (rebalancing discount): charge the higher left fee;
	// no chain data proves the interpolated floor is safe.
	ps.FeeSamples[1] = []FeeSample{
		{Amount: uint256.NewInt(0), FeeBps: 20},
		{Amount: uint256.NewInt(1000), FeeBps: 10},
	}
	for amt, want := range map[uint64]uint64{0: 20, 500: 20, 1000: 10} {
		got, err := ps.feeFor(1, uint256.NewInt(amt))
		require.NoError(t, err)
		assert.Equal(t, want, got, "amount %d", amt)
	}

	// Cut curve: the curve ends at the last surviving sample. Quotes above it are
	// refused — both at/above the cut and in the unknown gap before the cut.
	ps.FeeSamples[0] = []FeeSample{
		{Amount: uint256.NewInt(0), FeeBps: 6},
		{Amount: uint256.NewInt(1000), FeeBps: 10},
	}
	ps.FeeCutFrom[0] = uint256.NewInt(1500)
	got, err := ps.feeFor(0, uint256.NewInt(999))
	require.NoError(t, err)
	assert.Equal(t, uint64(10), got)
	got, err = ps.feeFor(0, uint256.NewInt(1000))
	require.NoError(t, err)
	assert.Equal(t, uint64(10), got)
	for _, amt := range []uint64{1001, 1500, 9999} {
		_, err = ps.feeFor(0, uint256.NewInt(amt))
		assert.ErrorIs(t, err, ErrFeeCurveIncomplete, "amount %d", amt)
	}

	// Cut at the first grid sample (only the amount-0 point survives): every
	// non-zero amount is refused, even below the cut.
	ps.FeeSamples[1] = []FeeSample{{Amount: uint256.NewInt(0), FeeBps: 20}}
	ps.FeeCutFrom[1] = uint256.NewInt(1000)
	_, err = ps.feeFor(1, uint256.NewInt(1))
	assert.ErrorIs(t, err, ErrFeeCurveIncomplete)
	_, err = ps.feeFor(1, uint256.NewInt(1000))
	assert.ErrorIs(t, err, ErrFeeCurveIncomplete)
}

// A rising segment whose upper point is on the plateau (the next sample has the
// same fee) must charge the upper fee: the curve is concave where it enters its
// cap (164 → 192 → 206), so the chord under-fees and over-quotes.
func TestPoolSimulator_feeFor_CapPlateau(t *testing.T) {
	t.Parallel()
	ps := newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		30, 40,
		"10000000000000000000000", "20000000000000",
		false,
	)
	ps.FeeSamples[0] = []FeeSample{
		{Amount: uint256.NewInt(0), FeeBps: 164},
		{Amount: uint256.NewInt(1000), FeeBps: 192},
		{Amount: uint256.NewInt(2000), FeeBps: 206},
		{Amount: uint256.NewInt(3000), FeeBps: 206},
	}
	assert.Equal(t, uint64(206), mustFee(t, ps, 0, 1500)) // cap-entering segment
	assert.Equal(t, uint64(206), mustFee(t, ps, 0, 2500)) // flat plateau

	// Rising into a NON-plateau upper point keeps the chord: the last grid sample
	// is the 33/32 tail and the curve may still be climbing there (chain-exact fee
	// 40 inside the last segment at executor block 53422720, old 5/4 grid).
	ps.FeeSamples[1] = []FeeSample{
		{Amount: uint256.NewInt(0), FeeBps: 38},
		{Amount: uint256.NewInt(1000), FeeBps: 102},
	}
	assert.Equal(t, uint64(70), mustFee(t, ps, 1, 500)) // 38 + ceil(64×500/1000)

	// A cut curve whose last surviving sample is the cap-entry point (the plateau sample
	// after it failed): charge the upper fee, as on chain (testdata/cap_segment.json).
	ps.FeeSamples[0] = ps.FeeSamples[0][:3]
	ps.FeeCutFrom[0] = uint256.NewInt(3000)
	assert.Equal(t, uint64(206), mustFee(t, ps, 0, 1500))
}

func mustFee(t *testing.T, ps *PoolSimulator, dir int, amt uint64) uint64 {
	t.Helper()
	fee, err := ps.feeFor(dir, uint256.NewInt(amt))
	require.NoError(t, err)
	return fee
}

// The chain fee moves in 2-bps steps: 120 fine samples inside two rising grid
// segments per direction at block 53434105 were ALL even (_brief/src/r5_steps.json).
// An odd ceil-chord value therefore under-fees; it must round up to the next even
// fee. Both pinned amounts are chain-sampled points where the plain ceil chord
// gives an odd fee BELOW the true fee (27 < 28 and 39 < 40).
func TestPoolSimulator_feeFor_EvenSteps(t *testing.T) {
	t.Parallel()
	ps := newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		30, 40,
		"10000000000000000000000", "20000000000000",
		false,
	)
	ps.FeeSamples[0] = []FeeSample{
		{Amount: uint256.NewInt(25473274), FeeBps: 26},
		{Amount: uint256.NewInt(26351663), FeeBps: 32},
		{Amount: uint256.NewInt(27230052), FeeBps: 34},
		{Amount: uint256.NewInt(28108441), FeeBps: 38},
		{Amount: uint256.NewInt(28986829), FeeBps: 44}, // 33/32 tail, last sample
	}
	// 26 + ceil(6×113340/878389) = 27 (odd) → 28, the chain fee at 25586614.
	assert.Equal(t, uint64(28), mustFee(t, ps, 0, 25586614))
	// 38 + ceil(6×85005/878388) = 39 (odd) → 40, the chain fee at 28193446.
	assert.Equal(t, uint64(40), mustFee(t, ps, 0, 28193446))
}

// Falling segments use the higher (left) fee: no chain data proves the floor is safe.
func TestPoolSimulator_feeFor_Falling(t *testing.T) {
	t.Parallel()
	ps := newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		30, 40,
		"10000000000000000000000", "20000000000000",
		false,
	)
	ps.FeeSamples[1] = []FeeSample{
		{Amount: uint256.NewInt(0), FeeBps: 20},
		{Amount: uint256.NewInt(1000), FeeBps: 10},
	}
	assert.Equal(t, uint64(20), mustFee(t, ps, 1, 1))
	assert.Equal(t, uint64(20), mustFee(t, ps, 1, 500))
	assert.Equal(t, uint64(10), mustFee(t, ps, 1, 1000))
}

// An empty curve (old snapshot or no grid) must refuse the quote, never fall
// back to the amount-0 reference fee.
func TestPoolSimulator_CalcAmountOut_NoFeeCurve(t *testing.T) {
	t.Parallel()
	ps := newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		30, 40,
		"10000000000000000000000", "20000000000000",
		false,
	)
	ps.FeeSamples[0] = nil
	_, err := ps.CalcAmountOut(poolpkg.CalcAmountOutParams{
		TokenAmountIn: poolpkg.TokenAmount{Token: ps.GetTokens()[0], Amount: big.NewInt(1e18)},
		TokenOut:      ps.GetTokens()[1],
	})
	assert.ErrorIs(t, err, ErrFeeCurveIncomplete)
}

func TestFeeGridAmounts(t *testing.T) {
	t.Parallel()

	// All 31 fractions distinct at a large maxIn, strictly increasing.
	amts := feeGridAmounts(uint256.NewInt(3200))
	require.Len(t, amts, len(feeGridFracs))
	assert.Equal(t, uint64(50), amts[0].Uint64()) // 3200/64
	assert.Equal(t, uint64(3200), amts[len(amts)-2].Uint64())
	assert.Equal(t, uint64(3300), amts[len(amts)-1].Uint64()) // 33/32 tail
	for i := 1; i < len(amts); i++ {
		assert.True(t, amts[i].Gt(amts[i-1]), "not increasing at %d", i)
	}

	// Tiny maxIn: fractions collapse onto the same wei amount and are deduplicated.
	amts = feeGridAmounts(uint256.NewInt(1))
	require.Len(t, amts, 1)
	assert.Equal(t, uint64(1), amts[0].Uint64())

	assert.Empty(t, feeGridAmounts(uint256.NewInt(0)))
}

// consumed accumulates the gross input of every same-direction swap (fee(consumed + amount)
// on chain), not only the last one.
func TestPoolSimulator_ConsumedAccumulates(t *testing.T) {
	t.Parallel()
	ps := newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		30, 40,
		"10000000000000000000000", "20000000000000",
		false,
	)
	tokens := ps.GetTokens()
	for _, amt := range []int64{100, 200, 300} {
		ps.UpdateBalance(pool.UpdateBalanceParams{
			TokenAmountIn:  pool.TokenAmount{Token: tokens[0], Amount: big.NewInt(amt)},
			TokenAmountOut: pool.TokenAmount{Token: tokens[1], Amount: big.NewInt(1)},
		})
	}
	assert.Equal(t, uint64(600), ps.consumed[0].Uint64())
	assert.Nil(t, ps.consumed[1])
}
