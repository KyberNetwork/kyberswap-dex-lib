package sd59x18

import "github.com/holiman/uint256"

// SD59x18 is a signed 59.18 fixed-point number, stored as two's complement.
type SD59x18 struct {
	value uint256.Int
}
