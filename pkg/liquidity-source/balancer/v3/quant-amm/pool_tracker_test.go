package quantamm

import (
	"testing"

	"github.com/KyberNetwork/int256"
	"github.com/stretchr/testify/assert"
)

// A pool with more than four tokens has its values in both arrays: the second weights must not land on the first
// multipliers, which follow the first weights in the same array.
func TestSplitWeightsAndMultipliers(t *testing.T) {
	ints := func(vs ...int64) (out []*int256.Int) {
		for _, v := range vs {
			out = append(out, int256.NewInt(v))
		}
		return out
	}
	weights, multipliers := splitWeightsAndMultipliers(ints(1, 2, 3, 4, -1, -2, -3, -4), ints(5, 6, -5, -6), 6)
	assert.Equal(t, ints(1, 2, 3, 4, 5, 6), weights)
	assert.Equal(t, ints(-1, -2, -3, -4, -5, -6), multipliers)

	weights, multipliers = splitWeightsAndMultipliers(ints(1, 2, 3, -1, -2, -3), nil, 3)
	assert.Equal(t, ints(1, 2, 3), weights)
	assert.Equal(t, ints(-1, -2, -3), multipliers)
}
