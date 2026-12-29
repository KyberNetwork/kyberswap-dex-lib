package camelot

import (
	"errors"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// errMath is an amount past 256 bits: the pair cannot hold it (its balances are capped at uint112).
var errMath = errors.New("CamelotPair: math overflow")

// mulDiv sets z = x*y/d over a 512-bit product.
func mulDiv(z, x, y, d *uint256.Int) error {
	if d.IsZero() {
		return errMath
	}
	if _, overflow := z.MulDivOverflow(x, y, d); overflow {
		return errMath
	}
	return nil
}

func add(z, x, y *uint256.Int) error {
	if _, overflow := z.AddOverflow(x, y); overflow {
		return errMath
	}
	return nil
}

func mul(z, x, y *uint256.Int) error {
	if _, overflow := z.MulOverflow(x, y); overflow {
		return errMath
	}
	return nil
}

func sub(z, x, y *uint256.Int) error {
	if _, underflow := z.SubOverflow(x, y); underflow {
		return errMath
	}
	return nil
}

// _f = x0 * (y * y / 1e18 * y / 1e18) / 1e18 + (x0 * x0 / 1e18 * x0 / 1e18) * y / 1e18
func _f(z, x0, y *uint256.Int) error {
	var a, b uint256.Int
	return errors.Join(
		mulDiv(&a, y, y, big256.BONE),
		mulDiv(&a, &a, y, big256.BONE),
		mulDiv(&a, x0, &a, big256.BONE),
		mulDiv(&b, x0, x0, big256.BONE),
		mulDiv(&b, &b, x0, big256.BONE),
		mulDiv(&b, &b, y, big256.BONE),
		add(z, &a, &b),
	)
}

// _d = 3 * x0 * (y * y / 1e18) / 1e18 + (x0 * x0 / 1e18 * x0 / 1e18);
func _d(z, x0, y *uint256.Int) error {
	var a, b, c uint256.Int
	return errors.Join(
		mulDiv(&b, y, y, big256.BONE),
		mul(&a, big256.U3, x0),
		mulDiv(&a, &a, &b, big256.BONE),
		mulDiv(&b, x0, x0, big256.BONE),
		mul(&b, &b, c.Div(x0, big256.BONE)),
		add(z, &a, &b),
	)
}
