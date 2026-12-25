package aavev3

import (
	"github.com/holiman/uint256"
)

func ParseConfiguration(configuration *uint256.Int) Extra {
	// Bit 56: reserve is active
	isActive := configuration[0]>>56&1 == 1

	// Bit 57: reserve is frozen
	isFrozen := configuration[0]>>57&1 == 1

	// Bit 60: asset is paused
	isPaused := configuration[0]>>60&1 == 1

	return Extra{
		IsActive: isActive,
		IsFrozen: isFrozen,
		IsPaused: isPaused,
	}
}

func ParseSupplyCap(configuration *uint256.Int) uint64 {
	// Bits 116-151: supply cap (36 bits)
	// Supply cap is in whole tokens (not scaled)
	// supplyCap == 0 means no cap
	var supplyCap uint256.Int
	return supplyCap.Rsh(configuration, 116).Uint64() & (1<<36 - 1)
}
