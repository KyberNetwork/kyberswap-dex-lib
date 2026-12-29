//nolint:testpackage
package helper

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
)

func TestNewBitMask(t *testing.T) {
	tests := []struct {
		start  uint
		end    uint
		expect *uint256.Int
	}{
		{
			start:  0,
			end:    10,
			expect: uint256.NewInt(0b1111111111),
		},
		{
			start:  5,
			end:    17,
			expect: uint256.NewInt(0b11111111111100000),
		},
	}

	for _, test := range tests {
		assert.Equal(t, test.expect, newBitMask(test.start, test.end))
	}
}

func TestSetMask(t *testing.T) {
	tests := []struct {
		n      *uint256.Int
		mask   *uint256.Int
		value  *uint256.Int
		expect *uint256.Int
	}{
		{
			n:      uint256.NewInt(0b1111111111111110101111111111100111),
			mask:   newBitMask(0, 10),
			value:  uint256.NewInt(0b0011110101),
			expect: uint256.NewInt(0b1111111111111110101111110011110101),
		},
		{
			n:      uint256.NewInt(0b1111111111111110101111111111100111),
			mask:   newBitMask(0, 10),
			value:  uint256.NewInt(0b11110011110101),
			expect: uint256.NewInt(0b1111111111111110101111110011110101),
		},
		{
			n:      uint256.NewInt(0b1111111111111110101111111111100111),
			mask:   newBitMask(5, 15),
			value:  uint256.NewInt(0b0011110101),
			expect: uint256.NewInt(0b1111111111111110101001111010100111),
		},
		{
			n:      uint256.NewInt(0b1111111111111110101111111111100111),
			mask:   newBitMask(5, 15),
			value:  uint256.NewInt(0b11110011110101),
			expect: uint256.NewInt(0b1111111111111110101001111010100111),
		},
	}

	for _, test := range tests {
		setMask(test.n, test.mask, test.value)
		assert.Equal(t, test.expect, test.n, "expect: %s, actual: %s", test.expect.Dec(), test.n.Dec())
	}
}
