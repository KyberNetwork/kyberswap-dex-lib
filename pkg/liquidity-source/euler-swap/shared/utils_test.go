package shared

import (
	"testing"

	"github.com/holiman/uint256"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConvertToAssets(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		shares      *uint256.Int
		totalAssets *uint256.Int
		totalSupply *uint256.Int
		want        *uint256.Int
	}{
		{
			// Controller-only vault appended by v2's pool_tracker: EulerAccountBalance
			// is set to 0 but totalAssets/totalSupply are never fetched (nil). Must not
			// panic — this is the exact prod SIGSEGV at utils.go:16.
			name:        "nil totals with zero shares -> 0 (controller-only vault)",
			shares:      uint256.NewInt(0),
			totalAssets: nil,
			totalSupply: nil,
			want:        uint256.NewInt(0),
		},
		{
			name:        "nil shares -> 0",
			shares:      nil,
			totalAssets: uint256.NewInt(100),
			totalSupply: uint256.NewInt(100),
			want:        uint256.NewInt(0),
		},
		{
			name:        "nil totalSupply -> shares 1:1",
			shares:      uint256.NewInt(42),
			totalAssets: uint256.NewInt(100),
			totalSupply: nil,
			want:        uint256.NewInt(42),
		},
		{
			name:        "nil totalAssets -> shares 1:1",
			shares:      uint256.NewInt(42),
			totalAssets: nil,
			totalSupply: uint256.NewInt(100),
			want:        uint256.NewInt(42),
		},
		{
			name:        "zero supply -> shares 1:1",
			shares:      uint256.NewInt(42),
			totalAssets: uint256.NewInt(0),
			totalSupply: uint256.NewInt(0),
			want:        uint256.NewInt(42),
		},
		{
			// (shares * (totalAssets + VirtualAmount)) / (totalSupply + VirtualAmount)
			// VirtualAmount = 1e6: (2 * (2e6 + 1e6)) / (1e6 + 1e6) = 6e6 / 2e6 = 3
			name:        "normal conversion",
			shares:      uint256.NewInt(2),
			totalAssets: uint256.NewInt(2_000_000),
			totalSupply: uint256.NewInt(1_000_000),
			want:        uint256.NewInt(3),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.NotPanics(t, func() {
				got := ConvertToAssets(tt.shares, tt.totalAssets, tt.totalSupply)
				assert.Zero(t, got.Cmp(tt.want), "got %s want %s", got, tt.want)
			})
		})
	}
}

// A quote for QuoteAmount is the stored price as it is; a call that returned none stores 0.
func TestQuotePrice(t *testing.T) {
	t.Parallel()
	q := uint256.NewInt(998480000000000000) // BSC USDT at $0.99848 in an 18-decimal USD unit of account
	require.Same(t, q, QuotePrice(q))
	require.True(t, QuotePrice(nil).IsZero())
}

// QuoteAmount is 10^18, needs no decimals, and stays below the uint128 inAmount bound of Euler's UniswapV3 adapter.
func TestQuoteAmount(t *testing.T) {
	t.Parallel()
	require.Equal(t, "1000000000000000000", QuoteAmount.String())
	require.LessOrEqual(t, QuoteAmount.BitLen(), 128)
}
