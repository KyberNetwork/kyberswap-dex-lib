package syncswapclassic

import (
	"errors"

	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// ErrMath is where the contract's checked math reverts.
var ErrMath = errors.New("math overflow, underflow or division by zero")

// getAmountOut sets amountOut = (amountIn * (MaxFee-swapFee) * reserveOut) / (reserveIn * MaxFee + amountInWithFee).
func getAmountOut(amountOut, amountIn, reserveIn, reserveOut, swapFee *uint256.Int) error {
	if amountIn.IsZero() {
		amountOut.Clear()
		return nil
	}

	var amountInWithFee, num, den uint256.Int
	if err := calAmountAfterFee(&amountInWithFee, amountIn, swapFee); err != nil {
		return err
	}
	_, of1 := num.MulOverflow(&amountInWithFee, reserveOut)
	_, of2 := den.MulOverflow(reserveIn, MaxFee)
	_, of3 := den.AddOverflow(&den, &amountInWithFee)
	if of1 || of2 || of3 || den.IsZero() {
		return ErrMath
	}
	amountOut.Div(&num, &den)
	return nil
}

// calAmountAfterFee sets res = amountIn * (MaxFee - swapFee).
func calAmountAfterFee(res, amountIn, swapFee *uint256.Int) error {
	var feeLeft uint256.Int
	if _, underflow := feeLeft.SubOverflow(MaxFee, swapFee); underflow {
		return ErrMath
	}
	if _, overflow := res.MulOverflow(amountIn, &feeLeft); overflow {
		return ErrMath
	}
	return nil
}

// https://github.com/syncswap/core-contracts/blob/5285a3a7b2b00ca8b7ffc5ae5ce6f6c6195e4aa7/contracts/pool/classic/SyncSwapClassicPool.sol#L506
// _getAmountIn requires amountOut <= reserveOut.
func _getAmountIn(amountIn, swapFee, amountOut, reserveIn, reserveOut *uint256.Int) error {
	if amountOut.IsZero() {
		amountIn.Clear()
		return nil
	}

	// amountIn = reserveIn * amountOut * MAX_FEE / ((reserveOut - amountOut) * (MAX_FEE - swapFee)) + 1
	var num, den, left, feeLeft uint256.Int
	_, of1 := num.MulOverflow(reserveIn, amountOut)
	_, of2 := num.MulOverflow(&num, MaxFee)
	_, of3 := left.SubOverflow(reserveOut, amountOut)
	_, of4 := feeLeft.SubOverflow(MaxFee, swapFee)
	_, of5 := den.MulOverflow(&left, &feeLeft)
	if of1 || of2 || of3 || of4 || of5 || den.IsZero() {
		return ErrMath
	}
	amountIn.Add(amountIn.Div(&num, &den), big256.U1)
	return nil
}
