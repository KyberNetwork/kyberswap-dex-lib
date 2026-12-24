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

// SwapDy is the absolute change of the to asset's cash for a change dx of the from asset's cash, on the curve with
// amplification a. It panics where the contract reverts.
func SwapDy(ax, ay, lx, ly, dx, a *uint256.Int) *uint256.Int {
	// d = ax + ay - a * (lx^2/ax + ly^2/ay) and b are signed: magnitude and sign
	sum := Add(ax, ay)
	w := WMul(a, Add(Div(Mul(lx, lx), ax), Div(Mul(ly, ly), ay)))
	var d uint256.Int
	_, dNeg := d.SubOverflow(sum, w)
	if dNeg {
		d.Neg(&d)
	}

	rx := WDiv(Add(ax, dx), lx)
	// u = lx * (rx - a/rx) / ly, floored
	var t uint256.Int
	_, tNeg := t.SubOverflow(rx, WDiv(a, rx))
	if tNeg {
		t.Neg(&t)
	}
	u := floorDiv(Mul(lx, &t), tNeg, ly)

	// v = WDiv(d, ly), floored: (d*WAD + ly/2) / ly
	n := Mul(&d, big256.BONE)
	nNeg, overflow := big256.AddSigned(n, dNeg, new(uint256.Int).Rsh(ly, 1))
	if overflow {
		panic(ErrMathOverflow)
	}
	v := floorDiv(n, nNeg, ly)

	// b = u - v; u and v are int256 in the contract
	b := new(uint256.Int).Sub(u, v) // two's complement
	bNeg := b.Sign() < 0
	if bNeg {
		b.Neg(b)
	}

	ry := solveQuad(b, bNeg, a)
	dy := WMul(ly, ry)
	if dy.Lt(ay) {
		return dy.Sub(ay, dy)
	}
	return dy.Sub(dy, ay)
}

// floorDiv divides a magnitude of the given sign by y > 0, rounding down, into two's complement.
func floorDiv(x *uint256.Int, neg bool, y *uint256.Int) *uint256.Int {
	var q, r uint256.Int
	q.DivMod(x, y, &r)
	if neg {
		if !r.IsZero() {
			q.AddUint64(&q, 1)
		}
		q.Neg(&q)
	}
	return &q
}

// solveQuad returns (sqrt(b^2 + 4c*WAD) - b) / 2, given b as a magnitude and sign.
func solveQuad(b *uint256.Int, bNeg bool, c *uint256.Int) *uint256.Int {
	z := signedSafeMathSqrt(Add(Mul(b, b), Mul(Mul(c, big256.U4), big256.BONE)), b)
	if bNeg {
		z = Add(z, b)
	} else {
		z = Sub(z, b) // sqrt >= b, so no underflow
	}
	return z.Rsh(z, 1)
}

// signedSafeMathSqrt is the Babylonian sqrt of y, starting from |guess| when it is in (0, y].
func signedSafeMathSqrt(y, guess *uint256.Int) *uint256.Int {
	z := new(uint256.Int)
	if y.CmpUint64(3) > 0 {
		if !guess.IsZero() && !guess.Gt(y) {
			z.Set(guess)
		} else {
			z.Set(y)
		}
		var x, q uint256.Int
		x.Rsh(x.Add(q.Div(y, z), z), 1)
		for !x.Eq(z) {
			z.Set(&x)
			x.Rsh(x.Add(q.Div(y, &x), &x), 1)
		}
	} else if !y.IsZero() {
		z.SetOne()
	}

	return z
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
