package platypus

import (
	"github.com/holiman/uint256"
)

// The helpers below panic with ErrMathOverflow where the contract reverts; _quoteFrom recovers them.

func add(x, y *uint256.Int) *uint256.Int {
	z, overflow := new(uint256.Int).AddOverflow(x, y)
	if overflow {
		panic(ErrMathOverflow)
	}
	return z
}

func sub(x, y *uint256.Int) *uint256.Int {
	z, underflow := new(uint256.Int).SubOverflow(x, y)
	if underflow {
		panic(ErrMathOverflow)
	}
	return z
}

func mul(x, y *uint256.Int) *uint256.Int {
	z, overflow := new(uint256.Int).MulOverflow(x, y)
	if overflow {
		panic(ErrMathOverflow)
	}
	return z
}

// wmul
// https://github.com/platypus-finance/core/blob/ce7a98d5a12aa54d3f9b31777b6dde8f1f771318/contracts/libraries/DSMath.sol#L25
func wmul(
	x *uint256.Int,
	y *uint256.Int,
) *uint256.Int {
	z := add(mul(x, y), halfWAD)
	return z.Div(z, WAD)
}

// wdiv
// https://github.com/platypus-finance/core/blob/ce7a98d5a12aa54d3f9b31777b6dde8f1f771318/contracts/libraries/DSMath.sol#L30
func wdiv(
	x *uint256.Int,
	y *uint256.Int,
) (*uint256.Int, error) {
	// this check doesn't have in the original smart contract, but we need it here to avoid division by zero
	if y == nil || y.IsZero() {
		return nil, ErrDivisionByZero
	}

	z := add(mul(x, WAD), new(uint256.Int).Rsh(y, 1))
	return z.Div(z, y), nil
}

// rpow exponentiation by squaring
// https://github.com/platypus-finance/core/ blob/ce7a98d5a12aa54d3f9b31777b6dde8f1f771318/contracts/libraries/DSMath.sol#L53
func rpow(
	x *uint256.Int,
	n *uint256.Int,
) *uint256.Int {
	var z *uint256.Int

	e := *n
	if e.Uint64()&1 != 0 {
		z = x
	} else {
		z = RAY
	}

	for e.Rsh(&e, 1); !e.IsZero(); e.Rsh(&e, 1) {
		x = rmul(x, x)

		if e.Uint64()&1 != 0 {
			z = rmul(z, x)
		}
	}

	return z
}

// rmul
// https://github.com/platypus-finance/core/blob/ce7a98d5a12aa54d3f9b31777b6dde8f1f771318/contracts/libraries/DSMath.sol#L66
func rmul(
	x *uint256.Int,
	y *uint256.Int,
) *uint256.Int {
	z := add(mul(x, y), halfRAY)
	return z.Div(z, RAY)
}
