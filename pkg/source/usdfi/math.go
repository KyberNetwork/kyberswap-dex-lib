package usdfi

import (
	"errors"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// errMath is where the pair's checked math reverts.
var errMath = errors.New("math overflow")

// reference from smart-contract:
//
//	function getAmountOut(uint amountIn, address tokenIn) external view returns (uint)
//	https://bscscan.com/address/0x37c395d62668599182DF288535C19D7Df48F2E17#code
func getAmountOut(amountIn, reserveIn, reserveOut, decimalIn, decimalOut, swapFee *uint256.Int,
	stable bool) (*uint256.Int, error) {
	amountAfterFee, err := calAmountAfterFee(amountIn, swapFee)
	if err != nil {
		return nil, err
	}

	return getExactQuote(amountAfterFee, reserveIn, reserveOut, decimalIn, decimalOut, stable)
}

func getExactQuote(amountIn, reserveIn, reserveOut, decimalIn, decimalOut *uint256.Int,
	stable bool) (*uint256.Int, error) {
	amountOut := new(uint256.Int)

	if amountIn.IsZero() {
		return amountOut, nil
	}

	if stable {
		var xy, x, y, in uint256.Int
		if err := _k(&xy, reserveIn, reserveOut, decimalIn, decimalOut); err != nil {
			return nil, err
		}
		if err := errors.Join(
			mulDiv(&x, reserveIn, big256.BONE, decimalIn),
			mulDiv(&y, reserveOut, big256.BONE, decimalOut),
			mulDiv(&in, amountIn, big256.BONE, decimalIn),
		); err != nil {
			return nil, err
		}
		if _, overflow := x.AddOverflow(&in, &x); overflow {
			return nil, errMath
		}

		newY, err := _get_y(&x, &xy, &y)
		if err != nil {
			return nil, err
		}
		if newY.Gt(&y) { // nothing to pay out
			return amountOut, nil
		}
		if err := mulDiv(amountOut, y.Sub(&y, newY), decimalOut, big256.BONE); err != nil {
			return nil, err
		}
	} else {
		// (x*In)/(y+In)
		var denominator uint256.Int
		if _, overflow := denominator.AddOverflow(reserveIn, amountIn); overflow {
			return nil, errMath
		}
		if err := mulDiv(amountOut, amountIn, reserveOut, &denominator); err != nil {
			return nil, err
		}
	}

	valid, err := validateAmountOut(amountIn, amountOut, reserveIn, reserveOut, decimalIn, decimalOut, stable)
	if err != nil {
		return nil, err
	} else if !valid {
		return new(uint256.Int), nil
	}

	return amountOut, nil
}

// In - (fee*In)/Bone, floored at zero: a fee above the input leaves nothing to swap.
func calAmountAfterFee(amountIn, swapFee *uint256.Int) (*uint256.Int, error) {
	var fee uint256.Int
	if err := mulDiv(&fee, swapFee, amountIn, big256.BONE); err != nil {
		return nil, err
	}
	if fee.Gt(amountIn) {
		return new(uint256.Int), nil
	}

	return new(uint256.Int).Sub(amountIn, &fee), nil
}

// mulDiv sets z = x*y/d over a 512-bit product.
func mulDiv(z, x, y, d *uint256.Int) error {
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

// _k is the stable curve's x3y+y3x over the reserves scaled to 18 decimals.
func _k(z, x, y, decimals0, decimals1 *uint256.Int) error {
	var _x, _y, _a, _b, _c uint256.Int
	if err := errors.Join(
		mulDiv(&_x, x, big256.BONE, decimals0),
		mulDiv(&_y, y, big256.BONE, decimals1),
	); err != nil {
		return err
	}

	return errors.Join(
		mulDiv(&_a, &_x, &_y, big256.BONE),
		mulDiv(&_b, &_x, &_x, big256.BONE),
		mulDiv(&_c, &_y, &_y, big256.BONE),
		add(&_b, &_b, &_c),
		mulDiv(z, &_a, &_b, big256.BONE),
	)
}

func _get_y(x0, xy, y0 *uint256.Int) (*uint256.Int, error) {
	y := new(uint256.Int).Set(y0)

	var k, d, dy uint256.Int
	for range 255 {
		if err := errors.Join(_f(&k, x0, y), _d(&d, x0, y)); err != nil {
			return nil, err
		}
		if d.IsZero() {
			break
		}

		below := k.Lt(xy)
		if below {
			dy.Sub(xy, &k)
		} else {
			dy.Sub(&k, xy)
		}
		if err := mulDiv(&dy, &dy, big256.BONE, &d); err != nil {
			return nil, err
		}

		if below {
			if err := add(y, y, &dy); err != nil {
				return nil, err
			}
		} else if _, underflow := y.SubOverflow(y, &dy); underflow {
			return nil, errMath
		}

		if dy.CmpUint64(1) <= 0 {
			break
		}
	}

	return y, nil
}

// _f is x0*(y*y/1e18*y/1e18)/1e18 + (x0*x0/1e18*x0/1e18)*y/1e18.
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

// _d is 3*x0*(y*y/1e18)/1e18 + (x0*x0/1e18*x0/1e18).
func _d(z, x0, y *uint256.Int) error {
	var a, b uint256.Int
	return errors.Join(
		mulDiv(&b, y, y, big256.BONE),
		mul(&a, big256.U3, x0),
		mulDiv(&a, &a, &b, big256.BONE),
		mulDiv(&b, x0, x0, big256.BONE),
		mulDiv(&b, &b, x0, big256.BONE),
		add(z, &a, &b),
	)
}

// validateAmountOut mirrors the pair's `require(_k(balances) >= _k(reserves), 'K')`.
// amountOut is at most reserveOut, so the subtraction cannot wrap.
func validateAmountOut(amountIn, amountOut, reserveIn, reserveOut, decimalIn, decimalOut *uint256.Int,
	stable bool) (bool, error) {
	var balanceIn, balanceOut, after, before uint256.Int
	if err := add(&balanceIn, reserveIn, amountIn); err != nil {
		return false, err
	}
	balanceOut.Sub(reserveOut, amountOut)

	if !stable { // xy >= k
		_, afterOverflow := after.MulOverflow(&balanceIn, &balanceOut)
		if err := mul(&before, reserveIn, reserveOut); err != nil {
			return false, err
		}
		return afterOverflow || !after.Lt(&before), nil
	}

	if err := errors.Join(
		_k(&after, &balanceIn, &balanceOut, decimalIn, decimalOut),
		_k(&before, reserveIn, reserveOut, decimalIn, decimalOut),
	); err != nil {
		return false, err
	}

	return !after.Lt(&before), nil
}
