package oortprop

import (
	"math/bits"

	"github.com/holiman/uint256"
)

// mulWide multiplies little-endian limbs by one uint256 word. dst has four
// extra limbs, starts at zero and does not overlap x. Each inner sum is at
// most (2^64-1)^2 + 2*(2^64-1), so its carry fits in one limb.
func mulWide(dst, x []uint64, y *uint256.Int) {
	for i, v := range x {
		var carry uint64
		for j, w := range y {
			hi, lo := bits.Mul64(v, w)
			lo, c := bits.Add64(lo, dst[i+j], 0)
			hi += c
			dst[i+j], c = bits.Add64(lo, carry, 0)
			carry = hi + c
		}
		dst[i+4] = carry
	}
}

// The invariant level is a rational. Comparing cross-products avoids
// rounding at the diagonal and at a possible integer quote boundary.
type level struct {
	num [12]uint64
	den uint256.Int
}

func (l *level) atLeast(other *level) bool {
	var a, b [16]uint64
	mulWide(a[:], l.num[:], &other.den)
	mulWide(b[:], other.num[:], &l.den)
	for i := len(a) - 1; i >= 0; i-- {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return true
}

// level evaluates PairQuoteMath.valueLevel with a common denominator.
// The bound x,y < 2^192 and the curve bounds give a 256-bit denominator,
// (gx*x + hy*y)*nRight and d²*pt fit in 512 bits, and both final terms
// fit in 768 bits. Subtract the penalty before doing any division.
func (c *invariant) level(x, y uint256.Int) level {
	if x.IsZero() && y.IsZero() {
		return level{den: uint256.Int{1}}
	}
	lambda, n := c.left, c.nRight
	if x.Gt(&y) {
		lambda, n = c.right, c.nLeft
	}
	l := level{den: add(mul(q58, x), mul(lambda, y))}
	var a, b [8]uint64
	mulWide(a[:], x[:], &c.gx)
	mulWide(b[:], y[:], &c.hy)
	var carry uint64
	for i := range a {
		a[i], carry = bits.Add64(a[i], b[i], carry)
	}
	var linear [12]uint64
	mulWide(linear[:], a[:], &c.nRight)
	mulWide(l.num[:], linear[:8], &l.den)
	if x != y && !c.pt.IsZero() {
		d := absDiff(x, y)
		r := mul(mul(q58, c.left), n)
		var square [8]uint64
		var scaled, penalty [12]uint64
		mulWide(square[:], d[:], &d)
		mulWide(scaled[:], square[:], &c.pt)
		mulWide(penalty[:], scaled[:8], &r)
		var borrow uint64
		for i := range l.num {
			l.num[i], borrow = bits.Sub64(l.num[i], penalty[i], borrow)
		}
	}
	return l
}
