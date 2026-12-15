package hyperamm

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newFeeSimulator() *PoolSimulator {
	return newTestSimulator(
		"500000000000000000000000000", "500000000000000000000000000",
		30, 40,
		"10000000000000000000000", "20000000000000",
		false,
	)
}

func samples(pts ...uint64) []FeeSample {
	out := make([]FeeSample, 0, len(pts)/2)
	for i := 0; i < len(pts); i += 2 {
		out = append(out, FeeSample{Amount: uint256.NewInt(pts[i]), FeeBps: pts[i+1]})
	}
	return out
}

// feeFor interpolates the tracked curve between samples. The rules below each fail the
// quote against the chain when removed (see the executor captures in pool_simulator_test.go).
func TestPoolSimulator_feeFor(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		samples []FeeSample
		cutFrom uint64 // 0 = uncut curve
		amount  uint64
		want    uint64
	}{
		// Chord rounded UP, then to the next even fee: the chain moves in 2-bps steps.
		"chord rounds up and to even": {samples(0, 6, 1000, 10, 2000, 20), 0, 1, 8},
		"chord mid segment":           {samples(0, 6, 1000, 10, 2000, 20), 0, 500, 8},
		"chord odd rounds to even":    {samples(0, 6, 1000, 10, 2000, 20), 0, 1500, 16},
		"exact knot":                  {samples(0, 6, 1000, 10, 2000, 20), 0, 1000, 10},
		"clamped above last sample":   {samples(0, 6, 1000, 10, 2000, 20), 0, 9999, 20},
		// Chain-sampled amounts where the plain ceil chord is odd and BELOW the chain fee (27 < 28, 39 < 40).
		"chain even step 28": {samples(25473274, 26, 26351663, 32, 27230052, 34, 28108441, 38, 28986829, 44), 0, 25586614, 28},
		"chain even step 40": {samples(25473274, 26, 26351663, 32, 27230052, 34, 28108441, 38, 28986829, 44), 0, 28193446, 40},
		// The curve is concave where it enters its cap (164 -> 192 -> 206): the segment into a plateau charges the upper fee.
		"cap-entering segment": {samples(0, 164, 1000, 192, 2000, 206, 3000, 206), 0, 1500, 206},
		"plateau":              {samples(0, 164, 1000, 192, 2000, 206, 3000, 206), 0, 2500, 206},
		// The last sample of an uncut curve is NOT assumed to be a plateau: chord.
		"rising into non-plateau tail": {samples(0, 38, 1000, 102), 0, 500, 70},
		// Falling curve: the higher left fee.
		"falling segment": {samples(0, 20, 1000, 10), 0, 500, 20},
		// Cut curve: the last rising segment charges the upper fee; above the last sample the quote is refused.
		"cut curve last segment":      {samples(0, 164, 1000, 192, 2000, 206), 3000, 1500, 206},
		"cut curve below last":        {samples(0, 6, 1000, 10), 1500, 999, 10},
		"cut curve at last sample":    {samples(0, 6, 1000, 10), 1500, 1000, 10},
		"cut curve gap before cut":    {samples(0, 6, 1000, 10), 1500, 1001, 0},
		"cut curve at cut":            {samples(0, 6, 1000, 10), 1500, 1500, 0},
		"cut at the first grid point": {samples(0, 20), 1000, 1, 0},
		"no curve":                    {nil, 0, 12345, 0},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ps := newFeeSimulator()
			ps.FeeSamples[0] = tc.samples
			if tc.cutFrom != 0 {
				ps.FeeCutFrom[0] = uint256.NewInt(tc.cutFrom)
			}
			fee, err := ps.feeFor(0, uint256.NewInt(tc.amount))
			if tc.want == 0 {
				assert.ErrorIs(t, err, ErrFeeCurveIncomplete)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, fee)
		})
	}
}

func TestFeeGridAmounts(t *testing.T) {
	t.Parallel()

	// All fractions distinct at a large maxIn, strictly increasing.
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
