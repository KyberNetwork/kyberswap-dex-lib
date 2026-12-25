package velodromev2

import (
	"errors"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// a library for performing overflow-safe math, courtesy of DappHub (https://github.com/dapphub/ds-math)

// library SafeMathUniswap {
//     function add(uint x, uint y) internal pure returns (uint z) {
//         require((z = x + y) >= x, 'ds-math-add-overflow');
//     }

//     function sub(uint x, uint y) internal pure returns (uint z) {
//         require((z = x - y) <= x, 'ds-math-sub-underflow');
//     }

//     function mul(uint x, uint y) internal pure returns (uint z) {
//         require(y == 0 || (z = x * y) / y == x, 'ds-math-mul-overflow');
//     }
// }

var (
	ErrDSMathAddOverflow  = errors.New("ds-math-add-overflow")
	ErrDSMathSubUnderflow = errors.New("ds-math-sub-underflow")
	ErrDSMathMulOverflow  = errors.New("ds-math-mul-overflow")

	ErrArithmeticOverflow = errors.New("arithmetic underflow or overflow")
	ErrDivisionByZero     = errors.New("division or modulo by zero")
)

func SafeAdd(x, y *uint256.Int) *uint256.Int {
	z := new(uint256.Int).Add(x, y)
	if z.Cmp(x) >= 0 {
		return z
	}

	panic(ErrDSMathAddOverflow)
}

func SafeSub(x, y *uint256.Int) *uint256.Int {
	z := new(uint256.Int).Sub(x, y)
	if z.Cmp(x) <= 0 {
		return z
	}

	panic(ErrDSMathSubUnderflow)
}

func SafeMul(x, y *uint256.Int) *uint256.Int {
	z := new(uint256.Int).Mul(x, y)
	if y.CmpUint64(0) == 0 || new(uint256.Int).Div(z, y).Cmp(x) == 0 {
		return z
	}

	panic(ErrDSMathMulOverflow)
}

func checkedAdd(z, x, y *uint256.Int) error {
	if _, overflow := z.AddOverflow(x, y); overflow {
		return ErrArithmeticOverflow
	}
	return nil
}

func checkedSub(z, x, y *uint256.Int) error {
	if _, overflow := z.SubOverflow(x, y); overflow {
		return ErrArithmeticOverflow
	}
	return nil
}

func checkedMul(z, x, y *uint256.Int) error {
	if _, overflow := z.MulOverflow(x, y); overflow {
		return ErrArithmeticOverflow
	}
	return nil
}

func checkedDiv(z, x, y *uint256.Int) error {
	if y.IsZero() {
		return ErrDivisionByZero
	}
	z.Div(x, y)
	return nil
}

func checkedMulDiv(z, x, y, d *uint256.Int) error {
	if err := checkedMul(z, x, y); err != nil {
		return err
	}
	return checkedDiv(z, z, d)
}

// CurveOverflows reports whether a Solidly pair's checked stable curve overflows at x0 and the starting y (both
// 1e18 units). For a huge x0 the x0^3*y term is the largest, and Newton only lowers y from there.
func CurveOverflows(x0, y *uint256.Int) bool {
	var t uint256.Int
	_, o1 := t.MulOverflow(x0, x0)
	_, o2 := t.MulOverflow(t.Div(&t, big256.BONE), x0)
	_, o3 := t.MulOverflow(t.Div(&t, big256.BONE), y)
	return o1 || o2 || o3
}

// CoverAmountIn raises amountIn, in place, until covers accepts it. An exact-out estimate inverts the curve on scaled
// amounts and can be short by rounding; the step doubles, so at most twice the shortfall is added.
func CoverAmountIn(amountIn *uint256.Int, covers func(*uint256.Int) bool) error {
	if amountIn.IsZero() {
		amountIn.SetOne()
	}
	var step uint256.Int
	step.SetOne()
	for range 64 {
		if covers(amountIn) {
			return nil
		}
		if _, overflow := amountIn.AddOverflow(amountIn, &step); overflow {
			break
		}
		step.Lsh(&step, 1)
	}
	return ErrK
}
