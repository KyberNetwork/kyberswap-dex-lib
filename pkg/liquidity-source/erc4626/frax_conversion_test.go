package erc4626

import (
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

func TestFraxConversion(t *testing.T) {
	// Fraxtal block 44996445, with updateVaultTknOracle and previews in a single call.
	conversion := FraxConversion{
		AssetPrice: *uint256.NewInt(1000000000000000000),
		SharePrice: *uint256.NewInt(1224564731122603857),
		FeeFactor:  *uint256.NewInt(999999900000000000),
	}
	for _, fixture := range []struct {
		amount, want     string
		deposit, inverse bool
	}{
		{"1000000000000000000", "816616610445135916", true, false},
		{"1000000000000000000", "1224564608666130744", false, false},
		{"1000000000000000000", "1224564853579089215", true, true},
		{"1000000000000000000", "816616773768482505", false, true},
		{"123456789101112131415", "100816864652190186952", true, false},
		{"123456789101112131415", "151180814632780412436", false, false},
		{"123456789101112131415", "151180844868947874419", true, true},
		{"123456789101112131415", "100816884815566141898", false, true},
	} {
		var actual uint256.Int
		require.NoError(t, conversion.amount(&actual, uint256.MustFromDecimal(fixture.amount), fixture.deposit, fixture.inverse))
		require.Equal(t, fixture.want, actual.Dec())
	}
}
