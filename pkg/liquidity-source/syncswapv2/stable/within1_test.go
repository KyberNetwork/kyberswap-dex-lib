package syncswapv2stable

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
)

// The contract's within1 is |a-b| <= 1 on both sides; its Newton loops stop there.
func TestWithin1(t *testing.T) {
	t.Parallel()
	one, two, three := uint256.NewInt(1), uint256.NewInt(2), uint256.NewInt(3)
	assert.True(t, within1(one, two))
	assert.True(t, within1(two, one))
	assert.False(t, within1(one, three))
}
