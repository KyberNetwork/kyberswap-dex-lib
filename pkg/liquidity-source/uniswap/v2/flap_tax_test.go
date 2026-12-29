package uniswapv2

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
)

func TestFlapEffectiveSellTax(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name                               string
		token, quote, postToken, postQuote int64
		want                               uint64
	}{
		{"no flush", 100, 100, 100, 100, 300},
		{"flush", 100, 100, 101, 99, 493},
		{"proportional liquidity addition", 100, 100, 120, 120, 300},
		{"extreme flush keeps a nonzero retained fraction", 1, 1_000_000, 1_000_000, 1, 9_999},
		{"empty post-flush reserve", 100, 100, 120, 0, 300},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := flapEffectiveSellTax(300, uint256.NewInt(uint64(tc.token)), uint256.NewInt(uint64(tc.quote)),
				uint256.NewInt(uint64(tc.postToken)), uint256.NewInt(uint64(tc.postQuote)))
			assert.Equal(t, tc.want, got)
		})
	}
}
