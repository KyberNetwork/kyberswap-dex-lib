package syncswapstable

import (
	"errors"

	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// ErrMath is where the contract's checked math reverts.
var ErrMath = errors.New("math overflow, underflow or division by zero")

var (
	u1999 = uint256.NewInt(1999)
	u2000 = uint256.NewInt(2000)
	u4000 = uint256.NewInt(4000)
)

// https://github.com/syncswap/core-contracts/blob/5285a3a7b2b00ca8b7ffc5ae5ce6f6c6195e4aa7/contracts/pool/stable/SyncSwapStablePool.sol#L494
func getAmountOut(amountOut, amountIn, reserveIn, reserveOut, swapFee,
	tokenInPrecisionMultiplier, tokenOutPrecisionMultiplier *uint256.Int) error {
	amountOut.Clear()
	if amountIn.IsZero() {
		return nil
	}

	var adjustedReserveIn, adjustedReserveOut, x, y, d uint256.Int
	_, of1 := adjustedReserveIn.MulOverflow(reserveIn, tokenInPrecisionMultiplier)
	_, of2 := adjustedReserveOut.MulOverflow(reserveOut, tokenOutPrecisionMultiplier)
	if of1 || of2 {
		return ErrMath
	}

	var feeDeductedAmountIn uint256.Int
	if err := calAmountAfterFee(&feeDeductedAmountIn, amountIn, swapFee); err != nil {
		return err
	}
	if err := computeDFromAdjustedBalances(&d, &adjustedReserveIn, &adjustedReserveOut); err != nil {
		return err
	}

	_, of1 = x.MulOverflow(&feeDeductedAmountIn, tokenInPrecisionMultiplier)
	_, of2 = x.AddOverflow(&adjustedReserveIn, &x)
	if of1 || of2 {
		return ErrMath
	}
	if err := getY(&y, &x, &d); err != nil {
		return err
	}

	// (adjustedReserveOut - y - 1) / tokenOutPrecisionMultiplier, not positive when y >= adjustedReserveOut
	if tokenOutPrecisionMultiplier.IsZero() {
		return ErrMath
	}
	if y.Lt(&adjustedReserveOut) {
		amountOut.Sub(&adjustedReserveOut, &y)
		amountOut.Sub(amountOut, big256.U1) // cannot wrap: adjustedReserveOut > y
		amountOut.Div(amountOut, tokenOutPrecisionMultiplier)
	}
	return nil
}

// https://github.com/syncswap/core-contracts/blob/5285a3a7b2b00ca8b7ffc5ae5ce6f6c6195e4aa7/contracts/pool/stable/SyncSwapStablePool.sol#L525
// _getAmountIn requires amountOut <= reserveOut.
func _getAmountIn(amountIn, swapFee, amountOut, reserveIn, reserveOut,
	tokenInPrecisionMultiplier, tokenOutPrecisionMultiplier *uint256.Int) error {
	amountIn.Clear()
	if amountOut.IsZero() {
		return nil
	}

	var adjustedReserveIn, adjustedReserveOut, out, x, y, d uint256.Int
	_, of1 := adjustedReserveIn.MulOverflow(reserveIn, tokenInPrecisionMultiplier)
	_, of2 := adjustedReserveOut.MulOverflow(reserveOut, tokenOutPrecisionMultiplier)
	_, of3 := out.MulOverflow(amountOut, tokenOutPrecisionMultiplier)
	if of1 || of2 || of3 {
		return ErrMath
	}
	if err := computeDFromAdjustedBalances(&d, &adjustedReserveIn, &adjustedReserveOut); err != nil {
		return err
	}

	if _, underflow := y.SubOverflow(&adjustedReserveOut, &out); underflow || !y.Gt(big256.U1) {
		amountIn.SetOne()
		return nil
	}

	if err := getY(&x, &y, &d); err != nil {
		return err
	}

	// amountIn = MAX_FEE * (x - adjustedReserveIn) / (MAX_FEE - swapFee) + 1;
	// amountIn /= tokenInPrecisionMultiplier;
	var diff, feeLeft uint256.Int
	_, of1 = diff.SubOverflow(&x, &adjustedReserveIn)
	_, of2 = feeLeft.SubOverflow(MaxFee, swapFee)
	_, of3 = diff.MulOverflow(&diff, MaxFee)
	if of1 || of2 || of3 || feeLeft.IsZero() || tokenInPrecisionMultiplier.IsZero() {
		return ErrMath
	}
	amountIn.Div(&diff, &feeLeft)
	amountIn.Add(amountIn, big256.U1)
	// The contract floors here, which leaves the output short: round up instead.
	amountIn.Add(amountIn, tokenInPrecisionMultiplier)
	amountIn.SubUint64(amountIn, 1)
	amountIn.Div(amountIn, tokenInPrecisionMultiplier)
	return nil
}

// calAmountAfterFee sets res = amountIn - amountIn * swapFee / MaxFee.
func calAmountAfterFee(res, amountIn, swapFee *uint256.Int) error {
	var feeIn uint256.Int
	if _, overflow := feeIn.MulOverflow(amountIn, swapFee); overflow {
		return ErrMath
	}
	feeIn.Div(&feeIn, MaxFee)
	if _, underflow := res.SubOverflow(amountIn, &feeIn); underflow {
		return ErrMath
	}
	return nil
}

func computeDFromAdjustedBalances(d, xp0, xp1 *uint256.Int) error {
	var s uint256.Int
	if _, overflow := s.AddOverflow(xp0, xp1); overflow {
		return ErrMath
	}
	if s.IsZero() {
		d.Clear()
		return nil
	}
	if xp0.IsZero() || xp1.IsZero() {
		return ErrMath
	}

	var s2000 uint256.Int
	if _, overflow := s2000.MulOverflow(u2000, &s); overflow {
		return ErrMath
	}

	var prevD, dp, num, den, tmp uint256.Int
	d.Set(&s)
	for range 256 {
		//uint dP = (((d * d) / xp0) * d) / xp1 / 4;
		if _, overflow := dp.MulOverflow(d, d); overflow {
			return ErrMath
		}
		dp.Div(&dp, xp0)
		if _, overflow := dp.MulOverflow(&dp, d); overflow {
			return ErrMath
		}
		dp.Div(&dp, xp1)
		dp.Div(&dp, big256.U4)
		prevD.Set(d)

		//d = (((2000 * s) + 2 * dP) * d) / ((2000 - 1) * d + 3 * dP);
		_, of1 := tmp.MulOverflow(big256.U2, &dp)
		_, of2 := num.AddOverflow(&s2000, &tmp)
		_, of3 := num.MulOverflow(&num, d)
		_, of4 := den.MulOverflow(u1999, d)
		_, of5 := tmp.MulOverflow(big256.U3, &dp)
		_, of6 := den.AddOverflow(&den, &tmp)
		if of1 || of2 || of3 || of4 || of5 || of6 || den.IsZero() {
			return ErrMath
		}
		d.Div(&num, &den)

		if within1(d, &prevD) {
			break
		}
	}

	return nil
}

func getY(y, x, d *uint256.Int) error {
	//uint c = (d * d) / (x * 2);
	var c, b, tmp uint256.Int
	_, of1 := c.MulOverflow(d, d)
	_, of2 := tmp.MulOverflow(x, big256.U2)
	if of1 || of2 || tmp.IsZero() {
		return ErrMath
	}
	c.Div(&c, &tmp)
	//c = (c * d) / 4000;
	if _, overflow := c.MulOverflow(&c, d); overflow {
		return ErrMath
	}
	c.Div(&c, u4000)

	//uint b = x + (d / 2000);
	if _, overflow := b.AddOverflow(x, tmp.Div(d, u2000)); overflow {
		return ErrMath
	}

	var yPrev, num, den uint256.Int
	y.Set(d)
	for range 256 {
		yPrev.Set(y)
		//y = (y * y + c) / (y * 2 + b - d);
		_, of1 = num.MulOverflow(y, y)
		_, of2 = num.AddOverflow(&num, &c)
		_, of3 := den.MulOverflow(y, big256.U2)
		_, of4 := den.AddOverflow(&den, &b)
		_, of5 := den.SubOverflow(&den, d)
		if of1 || of2 || of3 || of4 || of5 || den.IsZero() {
			return ErrMath
		}
		y.Div(&num, &den)

		if within1(y, &yPrev) {
			break
		}
	}

	return nil
}

// within1 is true when |a - b| <= 1, as the contract's Math.within1.
func within1(a, b *uint256.Int) bool {
	var diff uint256.Int
	if a.Gt(b) {
		return !diff.Sub(a, b).Gt(big256.U1)
	}

	return !diff.Sub(b, a).Gt(big256.U1)
}
