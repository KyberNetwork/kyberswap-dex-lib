package bancorv3

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
)

// Checked math in PoolCollection reverts; a wrap here returned a quote instead.
func TestTradeAmountAndFee_Overflow(t *testing.T) {
	t.Parallel()
	p := &poolCollection{}
	balance, fee := uint256.NewInt(1_000_000), uint256.NewInt(3000)

	for _, target := range []uint64{1_000_000, 2_000_000} {
		_, err := p._tradeAmountAndFeeByTargetAmount(balance, balance, fee, uint256.NewInt(target))
		assert.ErrorIs(t, err, ErrInsufficientLiquidity, target)
	}

	max := new(uint256.Int).SetAllOne()
	_, err := p._tradeAmountAndFeeBySourceAmount(balance, balance, fee, max)
	assert.ErrorIs(t, err, ErrInsufficientLiquidity)
}
