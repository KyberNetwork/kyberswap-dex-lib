package sd59x18

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/velocore-v2/math"
)

// https://github.com/velocore/velocore-contracts/blob/c29678e5acbe5e60fc018e08289b49e53e1492f3/lib/prb-math/src/sd59x18/Math.sol#L480
func (z *SD59x18) Log2(x *SD59x18) (*SD59x18, error) {
	xInt := x.value
	if xInt.Sign() <= 0 {
		return nil, Err_PRBMath_SD59x18_Log_InputTooSmall
	}

	negative := xInt.Lt(uUNIT)
	if negative {
		xInt.Div(uUNIT_SQUARED, &xInt)
	}

	var tmp uint256.Int
	n := math.Common.Msb(tmp.Div(&xInt, uUNIT))

	var resultInt, y, doubleUnit, delta uint256.Int
	resultInt.Mul(n, uUNIT)
	y.Rsh(&xInt, uint(n.Uint64()))
	if !y.Eq(uUNIT) {
		doubleUnit.SetUint64(2e18)
		for delta.Set(uHALF_UNIT); !delta.IsZero(); delta.Rsh(&delta, 1) {
			y.Div(tmp.Mul(&y, &y), uUNIT)
			if !y.Lt(&doubleUnit) {
				resultInt.Add(&resultInt, &delta)
				y.Rsh(&y, 1)
			}
		}
	}

	if negative {
		resultInt.Neg(&resultInt)
	}
	z.value = resultInt

	return z, nil
}

// https://github.com/velocore/velocore-contracts/blob/c29678e5acbe5e60fc018e08289b49e53e1492f3/lib/prb-math/src/sd59x18/Math.sol#L201
func (z *SD59x18) Exp2(x *SD59x18) (*SD59x18, error) {
	xInt := x.value

	if xInt.Sign() < 0 {
		if xInt.Slt(uEXP2_MIN_INPUT) {
			z.value.Clear()
			return z, nil
		}

		var neg SD59x18
		neg.value.Neg(&xInt)
		t, err := new(SD59x18).Exp2(&neg)
		if err != nil {
			return z, err
		}

		z.value.Div(uUNIT_SQUARED, &t.value)

		return z, nil
	}

	if xInt.Sgt(uEXP2_MAX_INPUT) {
		return z, Err_PRBMath_SD59x18_Exp2_InputTooBig
	}

	var x192x64 uint256.Int
	x192x64.Div(x192x64.Lsh(&xInt, 64), uUNIT)
	z.value = *math.Common.Exp2(&x192x64)

	return z, nil
}

// https://github.com/velocore/velocore-contracts/blob/c29678e5acbe5e60fc018e08289b49e53e1492f3/lib/prb-math/src/sd59x18/Math.sol#L593
func (z *SD59x18) Pow(x *SD59x18, y *SD59x18) (*SD59x18, error) {
	xInt, yInt := x.value, y.value

	if xInt.IsZero() {
		z.value.Clear()
		if yInt.IsZero() {
			z.value = *uUNIT
		}

		return z, nil
	}

	if xInt.Eq(uUNIT) {
		z.value = *uUNIT
		return z, nil
	}

	if yInt.IsZero() {
		z.value = *uUNIT
		return z, nil
	}

	if yInt.Eq(uUNIT) {
		z.value = xInt
		return z, nil
	}

	log2, err := new(SD59x18).Log2(x)
	if err != nil {
		return z, err
	}

	mul, err := new(SD59x18).Mul(log2, y)
	if err != nil {
		return z, err
	}

	exp2, err := new(SD59x18).Exp2(mul)
	if err != nil {
		return z, err
	}

	z.value = exp2.value

	return z, nil
}

// https://github.com/velocore/velocore-contracts/blob/c29678e5acbe5e60fc018e08289b49e53e1492f3/lib/prb-math/src/sd59x18/Math.sol#L545
func (z *SD59x18) Mul(x, y *SD59x18) (*SD59x18, error) {
	xInt, yInt := x.value, y.value

	if xInt.Eq(uMIN_SD59x18) || yInt.Eq(uMIN_SD59x18) {
		return z, Err_PRBMath_SD59x18_Mul_InputTooSmall
	}

	var xAbs, yAbs uint256.Int
	result, err := math.Common.MulDiv18(xAbs.Abs(&xInt), yAbs.Abs(&yInt))
	if err != nil {
		return nil, err
	}

	if result.Gt(uMAX_SD59x18) {
		return z, Err_PRBMath_SD59x18_Mul_Overflow
	}

	if xInt.Sign() != yInt.Sign() {
		result.Neg(result)
	}

	z.value = *result

	return z, nil
}

// https://github.com/velocore/velocore-contracts/blob/c29678e5acbe5e60fc018e08289b49e53e1492f3/lib/prb-math/src/sd59x18/Math.sol#L121
func (z *SD59x18) Div(x, y *SD59x18) (*SD59x18, error) {
	if y.value.IsZero() {
		return nil, Err_PRBMath_SD59x18_Div_Overflow
	}

	xInt, yInt := x.value, y.value

	if xInt.Eq(uMIN_SD59x18) || yInt.Eq(uMIN_SD59x18) {
		return nil, Err_PRBMath_SD59x18_Div_InputTooSmall
	}

	var xAbs, yAbs uint256.Int
	result, err := math.Common.MulDiv(xAbs.Abs(&xInt), uUNIT, yAbs.Abs(&yInt))
	if err != nil {
		return z, err
	}

	if result.Gt(uMAX_SD59x18) {
		return z, Err_PRBMath_SD59x18_Div_Overflow
	}

	if xInt.Sign() != yInt.Sign() {
		result.Neg(result)
	}

	z.value = *result

	return z, nil
}
