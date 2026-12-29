package aavev3

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
)

// The supply cap (bits 116-151) straddles the second and third 64-bit words.
func TestParseSupplyCap(t *testing.T) {
	t.Parallel()
	var c uint256.Int
	c.Lsh(uint256.NewInt(0x900000005), 116)
	assert.Equal(t, uint64(0x900000005), ParseSupplyCap(&c))
}
