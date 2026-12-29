package syncswapstable

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The contract's within1 is |a-b| <= 1 on both sides; its Newton loops stop there.
func TestWithin1(t *testing.T) {
	t.Parallel()
	one, two, three := uint256.NewInt(1), uint256.NewInt(2), uint256.NewInt(3)
	assert.True(t, within1(one, two))
	assert.True(t, within1(two, one))
	assert.False(t, within1(one, three))
}

// The input quoted for an exact output must buy at least that output.
func TestCalcAmtIn_CoversAmountOut(t *testing.T) {
	t.Parallel()
	reserves := []*uint256.Int{uint256.NewInt(276926762767), uint256.NewInt(284081796016)}
	fee, mult := uint256.NewInt(40), uint256.NewInt(1_000_000_000_000)
	for _, want := range []uint64{1, 7, 999, 2083, 50_001, 1_234_567, 100_000_000_000} {
		var in, out uint256.Int
		require.NoError(t, _getAmountIn(&in, fee, uint256.NewInt(want), reserves[0], reserves[1], mult, mult))
		require.NoError(t, getAmountOut(&out, &in, reserves[0], reserves[1], fee, mult, mult))
		assert.GreaterOrEqual(t, out.Uint64(), want, "in %s", in.Dec())
	}
}
