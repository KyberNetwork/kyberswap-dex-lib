package wombat

import (
	"errors"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var (
	ErrMathOverflow = errors.New("math overflow")
	ErrDivByZero    = errors.New("division by zero")

	halfWAD = new(uint256.Int).Rsh(big256.BONE, 1)
)

// The DSMath helpers below panic with the errors above, where the contract reverts; Swap recovers them.

func Mul(x, y *uint256.Int) *uint256.Int {
	z, overflow := new(uint256.Int).MulOverflow(x, y)
	if overflow {
		panic(ErrMathOverflow)
	}
	return z
}

func Add(x, y *uint256.Int) *uint256.Int {
	z, overflow := new(uint256.Int).AddOverflow(x, y)
	if overflow {
		panic(ErrMathOverflow)
	}
	return z
}

func Sub(x, y *uint256.Int) *uint256.Int {
	z, underflow := new(uint256.Int).SubOverflow(x, y)
	if underflow {
		panic(ErrMathOverflow)
	}
	return z
}

func Div(x, y *uint256.Int) *uint256.Int {
	if y.IsZero() {
		panic(ErrDivByZero)
	}
	return new(uint256.Int).Div(x, y)
}

// WMul is (x*y + WAD/2) / WAD.
func WMul(x, y *uint256.Int) *uint256.Int {
	z := Add(Mul(x, y), halfWAD)
	return z.Div(z, big256.BONE)
}

// WDiv is (x*WAD + y/2) / y.
func WDiv(x, y *uint256.Int) *uint256.Int {
	return Div(Add(Mul(x, big256.BONE), new(uint256.Int).Rsh(y, 1)), y)
}

// ToWAD scales an amount of a token with d decimals to 18 decimals.
func ToWAD(x *uint256.Int, d uint8) *uint256.Int {
	if d < 18 {
		return Mul(x, big256.TenPow(18-d))
	}
	if d > 18 {
		return Div(x, big256.TenPow(d-18))
	}
	return new(uint256.Int).Set(x)
}

// FromWAD scales an 18-decimals amount to d decimals.
func FromWAD(x *uint256.Int, d uint8) *uint256.Int {
	if d < 18 {
		return Div(x, big256.TenPow(18-d))
	}
	if d > 18 {
		return Mul(x, big256.TenPow(d-18))
	}
	return new(uint256.Int).Set(x)
}
