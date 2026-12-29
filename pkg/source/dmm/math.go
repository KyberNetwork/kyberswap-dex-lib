package dmm

import (
	"errors"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var (
	ErrInsufficientInputAmount = errors.New("DMM: INSUFFICIENT_INPUT_AMOUNT")
	ErrInsufficientLiquidity   = errors.New("DMM: INSUFFICIENT_LIQUIDITY")
	ErrOverflow                = errors.New("DMM: OVERFLOW")
	ErrInvalidPool             = errors.New("DMM: invalid pool")
)

func GetAmountOut(
	amountIn *uint256.Int,
	reserveIn *uint256.Int,
	reserveOut *uint256.Int,
	vReserveIn *uint256.Int,
	vReserveOut *uint256.Int,
	feeInPrecision *uint256.Int,
) (*uint256.Int, error) {
	if amountIn.Sign() <= 0 {
		return nil, ErrInsufficientInputAmount
	}
	if reserveIn.Sign() <= 0 || reserveOut.Sign() <= 0 {
		return nil, ErrInsufficientLiquidity
	}
	// the pair uses SafeMath, so an overflow reverts on chain
	var feeFactor, amountInWithFee, numerator, denominator uint256.Int
	if _, overflow := feeFactor.SubOverflow(big256.BONE, feeInPrecision); overflow {
		return nil, ErrOverflow
	}
	if _, overflow := amountInWithFee.MulOverflow(amountIn, &feeFactor); overflow {
		return nil, ErrOverflow
	}
	amountInWithFee.Div(&amountInWithFee, big256.BONE)
	if _, overflow := numerator.MulOverflow(&amountInWithFee, vReserveOut); overflow {
		return nil, ErrOverflow
	}
	if _, overflow := denominator.AddOverflow(vReserveIn, &amountInWithFee); overflow {
		return nil, ErrOverflow
	}
	amountOut := new(uint256.Int).Div(&numerator, &denominator)
	if !amountOut.Lt(reserveOut) {
		return nil, ErrInsufficientLiquidity
	}
	return amountOut, nil
}
