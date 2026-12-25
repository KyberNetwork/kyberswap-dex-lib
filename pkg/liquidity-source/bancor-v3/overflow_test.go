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

// _performTrade casts the new trading liquidity to uint128, so a swap that lifts it above reverts.
func TestPerformTrade_Uint128Liquidity(t *testing.T) {
	t.Parallel()
	p := &poolCollection{NetworkFeePMM: uint256.NewInt(0)}
	balance := uint256.NewInt(1_000_000)
	trade := func(amount *uint256.Int) error {
		_, err := p._performTrade(&tradeIntermediateResult{
			BySourceAmount: true, SourceAmount: amount, Limit: uint256.NewInt(0), TradingFeePPM: uint256.NewInt(0),
			SourceBalance: balance, TargetBalance: balance, StakedBalance: balance,
		})
		return err
	}
	pow128 := new(uint256.Int).Lsh(uint256.NewInt(1), 128)
	assert.NoError(t, trade(new(uint256.Int).Sub(pow128, uint256.NewInt(1_000_001))))
	assert.ErrorIs(t, trade(new(uint256.Int).Sub(pow128, balance)), ErrInsufficientLiquidity)
}
