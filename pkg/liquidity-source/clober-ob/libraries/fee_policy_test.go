package cloberlib

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"

	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Mirrors FeePolicyLibrary: signed rate, rounding chosen by the rate's sign.
func TestFeePolicy(t *testing.T) {
	t.Parallel()
	rebate, fee := FeePolicy(500000-1000), FeePolicy(500000+1000)
	amount := uint256.NewInt(1_000_001)

	assert.Equal(t, "-1000", rebate.CalculateFee(amount, false).Dec())
	assert.Equal(t, "1001", rebate.CalculateOriginalAmount(uint256.NewInt(1000), false).Dec())
	assert.Equal(t, "1000", fee.CalculateOriginalAmount(amount.SetUint64(1000), false).Dec())
}

// The contract reverts when base * price overflows; a truncated quote is wrong.
func TestBaseToQuote_Overflow(t *testing.T) {
	t.Parallel()
	_, err := BaseToQuote(0, new(uint256.Int).Lsh(u256.U1, 200), false)
	assert.ErrorIs(t, err, ErrOverflow)
}
