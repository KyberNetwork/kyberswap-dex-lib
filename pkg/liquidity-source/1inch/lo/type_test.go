package lo1inch

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
)

// A nil balance (its balanceOf failed, or was not read) must drop the order, not panic.
func TestOrder_SetMakerBalance(t *testing.T) {
	t.Parallel()
	o := &Order{RemainingMakerAmount: uint256.NewInt(1)}
	o.SetMakerBalance(nil)
	assert.False(t, o.IsValid())
	o.SetMakerBalance(uint256.NewInt(1))
	assert.True(t, o.IsValid())
}
