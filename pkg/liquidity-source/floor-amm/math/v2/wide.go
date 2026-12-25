// Package floorv2 is a Go port of the protocol's v2 reference math (Rust: floor_math::v2): the one book (the row's
// constant-product ranges, the mirror segments of C and K, the floor flat at f, Bonding flat before graduation), its walk
// up (buy) and down (sell), the five fee legs and circulating supply. It reproduces golden/v2 bit for bit
// (golden_test.go). The Rust crate is the source; this follows it, never the other way.
//
// Every Rust u128 / U256 is a uint256.Int value; a Rust None is ErrOverflow. Amounts are uint64 math units / base units.
package floorv2

import "github.com/holiman/uint256"

// U is one Rust u128 (or U256) value.
type U = uint256.Int

// MathError is floor_math::MathError; the string is the variant's name, as the goldens print it.
type MathError string

func (e MathError) Error() string { return string(e) }

const (
	ErrOverflow         MathError = "Overflow"
	ErrNothingToDo      MathError = "NothingToDo"
	ErrBookEmpty        MathError = "BookEmpty"
	ErrSqrtRange        MathError = "SqrtRange"
	ErrRowTooManyRanges MathError = "RowTooManyRanges"
	ErrSlippageExceeded MathError = "SlippageExceeded"
)

// Round is v2::wide::Round.
type Round int

const (
	Down Round = iota
	Up
)

var zero U

func n(v uint64) U     { var z U; z.SetUint64(v); return z }
func pow2(k uint) U    { var z U; z.Lsh(uint256.NewInt(1), k); return z }
func add(a, b U) U     { var z U; z.Add(&a, &b); return z }
func sub(a, b U) U     { var z U; z.Sub(&a, &b); return z }
func mul(a, b U) U     { var z U; z.Mul(&a, &b); return z }
func lt(a, b U) bool   { return a.Lt(&b) }
func gt(a, b U) bool   { return a.Gt(&b) }
func le(a, b U) bool   { return !a.Gt(&b) }
func ge(a, b U) bool   { return !a.Lt(&b) }
func eq(a, b U) bool   { return a.Eq(&b) }
func isZ(a U) bool     { return a.IsZero() }
func fits128(a U) bool { return a.BitLen() <= 128 }
func umin(a, b U) U {
	if lt(a, b) {
		return a
	}
	return b
}
func umax(a, b U) U {
	if gt(a, b) {
		return a
	}
	return b
}

// to128 is U256::to_u128.
func to128(a U, err error) (U, error) {
	if err != nil {
		return zero, err
	}
	if !fits128(a) {
		return zero, ErrOverflow
	}
	return a, nil
}

// mulDiv is ⌊x·m ÷ d⌋ or the ceiling, exact over 512 bits; ErrOverflow when the quotient needs more than 256 bits, as the
// Rust's div_w (a ceiling past 2^256 too) or d = 0.
func mulDiv(x, m, d U, r Round) (U, error) {
	if isZ(d) {
		return zero, ErrOverflow
	}
	var q U
	if _, over := q.MulDivOverflow(&x, &m, &d); over {
		return zero, ErrOverflow
	}
	if r == Up {
		var rem U
		rem.MulMod(&x, &m, &d)
		if !isZ(rem) {
			if q.BitLen() == 256 && q.Eq(new(U).SetAllOne()) {
				return zero, ErrOverflow
			}
			q = add(q, n(1))
		}
	}
	return q, nil
}

// DivU256 is wide::div_u256: x ÷ d.
func DivU256(x, d U, r Round) (U, error) { return mulDiv(x, n(1), d, r) }

// MulDiv is wide::mul_div: a·b ÷ d as a u128.
func MulDiv(a, b, d U, r Round) (U, error) { return to128(mulDiv(a, b, d, r)) }

// MulShr is wide::mul_shr: a·b ÷ 2^k as a u128 (a, b under 2^128, k < 256).
func MulShr(a, b U, k uint, r Round) (U, error) { return to128(mulDiv(a, b, pow2(k), r)) }

// ShlDiv is wide::shl_div: x·2^k ÷ d (None when x·2^k needs more than 384 bits, as shl_w; k < 256).
func ShlDiv(x U, k uint, d U, r Round) (U, error) {
	if !isZ(x) && uint(x.BitLen())+k > 384 {
		return zero, ErrOverflow
	}
	return mulDiv(x, pow2(k), d, r)
}

// Isqrt is wide::isqrt: ⌊√n⌋.
func Isqrt(a U) U { var z U; z.Sqrt(&a); return z }
