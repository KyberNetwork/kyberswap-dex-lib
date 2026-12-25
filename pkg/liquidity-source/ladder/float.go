package ladder

import "github.com/holiman/uint256"

// ToFloat converts to the nearest float64, as big.Int.Float64 does; uint256.Float64 truncates.
func ToFloat(x *uint256.Int) float64 { return u256ToFloat(x) }

// FromFloat truncates a non-negative float64 to uint256. It reports false for NaN and for a value above 256 bits.
func FromFloat(f float64) (*uint256.Int, bool) { return u256FromFloat(f) }
