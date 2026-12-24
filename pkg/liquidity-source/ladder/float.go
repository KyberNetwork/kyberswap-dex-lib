package ladder

import "github.com/holiman/uint256"

// ToFloat converts to the nearest float64, as big.Int.Float64 does; uint256.Float64 truncates.
func ToFloat(x *uint256.Int) float64 { return u256ToFloat(x) }
