package fixedpoint

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// Solidity 0.8's checked operators. A checked uint256 or int256 operation that leaves its type reverts with
// Panic(0x11); a division or modulo by zero reverts with Panic(0x12). Each function is one operator of one
// expression: a Solidity expression `a * b / c` is Div(Mul(a, b), c), in that order, never fused.
//
// An `unchecked` block wraps instead: its operators are the plain uint256 methods (Add, Sub, Mul, Lsh) on the
// two's-complement word, and the porting code says so where it uses them.

// Add is the checked uint256 `x + y`.
func Add(x, y *uint256.Int) (z uint256.Int) {
	if _, overflow := z.AddOverflow(x, y); overflow {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	return z
}

// Sub is the checked uint256 `x - y`.
func Sub(x, y *uint256.Int) (z uint256.Int) {
	if _, underflow := z.SubOverflow(x, y); underflow {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	return z
}

// Mul is the checked uint256 `x * y`.
func Mul(x, y *uint256.Int) (z uint256.Int) {
	if _, overflow := z.MulOverflow(x, y); overflow {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	return z
}

// Div is the checked uint256 `x / y` (floor).
func Div(x, y *uint256.Int) (z uint256.Int) {
	if y.IsZero() {
		revert.Throw(revert.Panic(revert.PanicDivByZero))
	}
	z.Div(x, y)
	return z
}

// Mod is the checked uint256 `x % y`.
func Mod(x, y *uint256.Int) (z uint256.Int) {
	if y.IsZero() {
		revert.Throw(revert.Panic(revert.PanicDivByZero))
	}
	z.Mod(x, y)
	return z
}

// AddU is Add with a small constant right operand (`x + 1`, `hi + lo` against a literal).
func AddU(x *uint256.Int, y uint64) uint256.Int {
	var c uint256.Int
	c.SetUint64(y)
	return Add(x, &c)
}

// SubU is Sub with a small constant right operand.
func SubU(x *uint256.Int, y uint64) uint256.Int {
	var c uint256.Int
	c.SetUint64(y)
	return Sub(x, &c)
}

// MulU is Mul with a small constant right operand.
func MulU(x *uint256.Int, y uint64) uint256.Int {
	var c uint256.Int
	c.SetUint64(y)
	return Mul(x, &c)
}

// DivU is Div with a small nonzero constant divisor.
func DivU(x *uint256.Int, y uint64) uint256.Int {
	var c uint256.Int
	c.SetUint64(y)
	return Div(x, &c)
}

// minInt256 is -2^255, the int256 the checked signed operators guard.
var minInt256 = func() uint256.Int {
	var m uint256.Int
	m.Lsh(uint256.NewInt(1), 255)
	return m
}()

// isNeg reports whether the int256 word x is negative.
func isNeg(x *uint256.Int) bool { return x[3]>>63 == 1 }

// SAdd is the checked int256 `x + y` on two's-complement words.
func SAdd(x, y *uint256.Int) (z uint256.Int) {
	z.Add(x, y)
	// overflow iff both operands share a sign the result does not
	if isNeg(x) == isNeg(y) && isNeg(&z) != isNeg(x) {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	return z
}

// SSub is the checked int256 `x - y`.
func SSub(x, y *uint256.Int) (z uint256.Int) {
	z.Sub(x, y)
	// overflow iff the operands differ in sign and the result's sign is not x's
	if isNeg(x) != isNeg(y) && isNeg(&z) != isNeg(x) {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	return z
}

// SMul is the checked int256 `x * y`.
func SMul(x, y *uint256.Int) (z uint256.Int) {
	if x.IsZero() || y.IsZero() {
		return z
	}
	// the magnitudes' product must fit 2^255 (2^255 exactly only for a negative result)
	var ax, ay uint256.Int
	ax.Abs(x)
	ay.Abs(y)
	var p uint256.Int
	if _, overflow := p.MulOverflow(&ax, &ay); overflow {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	negative := isNeg(x) != isNeg(y)
	if isNeg(&p) && !(negative && p.Eq(&minInt256)) { //nolint:staticcheck // the source's own condition
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	if negative {
		z.Neg(&p)
	} else {
		z = p
	}
	return z
}

// SDiv is the checked int256 `x / y`, truncated toward zero: Panic(0x12) on a zero divisor, Panic(0x11) on
// type(int256).min / -1.
func SDiv(x, y *uint256.Int) (z uint256.Int) {
	if y.IsZero() {
		revert.Throw(revert.Panic(revert.PanicDivByZero))
	}
	if x.Eq(&minInt256) && y.Eq(&allOnes) {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	return sdiv(x, y)
}

// Neg is the checked int256 `-x`: Panic(0x11) on type(int256).min.
func Neg(x *uint256.Int) (z uint256.Int) {
	if x.Eq(&minInt256) {
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	z.Neg(x)
	return z
}

// SLt is the signed `x < y` on int256 words.
func SLt(x, y *uint256.Int) bool { return x.Slt(y) }

// allOnes is 2^256 - 1, also the int256 -1.
var allOnes = func() uint256.Int {
	var m uint256.Int
	m.SetAllOne()
	return m
}()

// sdiv is the EVM's SDIV: the quotient truncated toward zero, 0 for a zero divisor, min / -1 = min. It works on
// magnitudes on the stack (uint256.SDiv allocates its negations).
func sdiv(x, y *uint256.Int) (z uint256.Int) {
	if y.IsZero() {
		return z
	}
	var ax, ay uint256.Int
	ax.Abs(x)
	ay.Abs(y)
	z.Div(&ax, &ay)
	if isNeg(x) != isNeg(y) {
		z.Neg(&z)
	}
	return z
}

// SDivRaw is the EVM's SDIV (an unchecked int256 division or the `sdiv` opcode of an assembly block).
func SDivRaw(x, y *uint256.Int) uint256.Int { return sdiv(x, y) }
