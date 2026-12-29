package nadfun

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

func getAmountOut(amountIn, reserveIn, reserveOut, k *uint256.Int) (*uint256.Int, error) {
	var newReserveIn uint256.Int
	newReserveIn.Add(reserveIn, amountIn)

	var tmp uint256.Int
	tmp.Add(k, &newReserveIn)
	tmp.Sub(&tmp, big256.U1) // newReserveIn >= 1 as k + newReserveIn > 0
	newReserveOut := tmp.Div(&tmp, &newReserveIn)

	amountOut := newReserveOut.Sub(reserveOut, newReserveOut) // k <= reserveIn*reserveOut, else wraps as before
	if amountOut.IsZero() {
		return nil, ErrInsufficientLiquidity
	}

	return amountOut, nil
}

func getAmountIn(amountOut, reserveIn, reserveOut, k *uint256.Int) (*uint256.Int, error) {
	var newReserveOut uint256.Int
	newReserveOut.Sub(reserveOut, amountOut) // unchecked as before: wraps if amountOut > reserveOut, see buyExactOut
	if newReserveOut.IsZero() {
		return nil, ErrInsufficientLiquidity
	}

	var tmp uint256.Int
	tmp.Add(k, &newReserveOut)
	tmp.Sub(&tmp, big256.U1) // k + newReserveOut >= 1, non-zero above
	newReserveIn := tmp.Div(&tmp, &newReserveOut)

	amountIn := newReserveIn.Sub(newReserveIn, reserveIn) // newReserveOut < reserveOut, so newReserveIn >= reserveIn

	return amountIn, nil
}

// getFeeAmount rounds up, as the curve's calculateFeeAmount does.
func getFeeAmount(amount *uint256.Int, protocolFee *uint256.Int) *uint256.Int {
	if protocolFee.IsZero() {
		return uint256.NewInt(0)
	}

	var fee uint256.Int
	big256.MulDivUp(&fee, amount, protocolFee, FeeDenom)

	return &fee
}

func checkInvariant(virtualNative, virtualToken, k *uint256.Int) error {
	if new(uint256.Int).Mul(virtualNative, virtualToken).Lt(k) {
		return ErrInvariantViolation
	}
	return nil
}
