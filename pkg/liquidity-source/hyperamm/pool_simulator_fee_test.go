package hyperamm

import (
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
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
// of HyperAMMSwapRouter.previewLiquidityQuote at the same block. 0.1 and 0.5 WHYPE
// sit between fee samples: upward-rounded interpolation under-quotes by 591 and
// 14253 wei (≤5 bps, conservative) where the old amount-0 fee over-quoted ~176 bps.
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
			"10000000000000000":     "591117",  // 0.01 WHYPE, chain-exact (fee 8)
			"100000000000000000":    "5909399", // 0.1 WHYPE, chain 5909990 (−591 wei, fee ceil 11 vs 10)
			"200000000000000000":    "11809362",
			"490000000000000000":    "28480949",
			"500000000000000000":    "29030817", // 0.5 WHYPE, chain 29045070 (−14253 wei, fee ceil 189 vs 184)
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

	// No curve tracked → amount-0 reference fee fallback.
	assert.Equal(t, uint64(30), ps.feeFor(0, uint256.NewInt(12345)))
	assert.Equal(t, uint64(40), ps.feeFor(1, uint256.NewInt(12345)))

	ps.FeeSamples[0] = []FeeSample{
		{Amount: uint256.NewInt(0), FeeBps: 6},
		{Amount: uint256.NewInt(1000), FeeBps: 10},
		{Amount: uint256.NewInt(2000), FeeBps: 20},
	}
	for amt, want := range map[uint64]uint64{
		0:    6,  // first sample
		1:    7,  // 6 + ceil(4*1/1000)
		500:  8,  // 6 + ceil(4*500/1000)
		999:  10, // 6 + ceil(4*999/1000)
		1000: 10, // exact knot
		1500: 15, // 10 + ceil(10*500/1000)
		2000: 20, // last knot
		9999: 20, // clamped above the last sample
	} {
		assert.Equal(t, want, ps.feeFor(0, uint256.NewInt(amt)), "amount %d", amt)
	}

	// Decreasing curve (rebalancing discount): floor the decrease so the fee
	// stays on the conservative side.
	ps.FeeSamples[1] = []FeeSample{
		{Amount: uint256.NewInt(0), FeeBps: 20},
		{Amount: uint256.NewInt(1000), FeeBps: 10},
	}
	assert.Equal(t, uint64(20), ps.feeFor(1, uint256.NewInt(0)))
	assert.Equal(t, uint64(15), ps.feeFor(1, uint256.NewInt(500)))
	assert.Equal(t, uint64(10), ps.feeFor(1, uint256.NewInt(1000)))
}

func TestFeeGridAmounts(t *testing.T) {
	t.Parallel()

	// All 31 fractions distinct at a large maxIn, strictly increasing.
	amts := feeGridAmounts(uint256.NewInt(3200))
	require.Len(t, amts, len(feeGridFracs))
	assert.Equal(t, uint64(50), amts[0].Uint64()) // 3200/64
	assert.Equal(t, uint64(3200), amts[len(amts)-2].Uint64())
	assert.Equal(t, uint64(4000), amts[len(amts)-1].Uint64()) // 5/4 tail
	for i := 1; i < len(amts); i++ {
		assert.True(t, amts[i].Gt(amts[i-1]), "not increasing at %d", i)
	}

	// Tiny maxIn: fractions collapse onto the same wei amount and are deduplicated.
	amts = feeGridAmounts(uint256.NewInt(1))
	require.Len(t, amts, 1)
	assert.Equal(t, uint64(1), amts[0].Uint64())

	assert.Empty(t, feeGridAmounts(uint256.NewInt(0)))
}
