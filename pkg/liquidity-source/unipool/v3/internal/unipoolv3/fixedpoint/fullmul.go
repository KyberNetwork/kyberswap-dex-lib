package fixedpoint

import (
	"math/bits"

	"github.com/holiman/uint256"
)

// FullMul is the 512-bit product x·y as its high and low words: the `[p1 p0]` an assembly block builds with
// `mul(x, y)` and `mulmod(x, y, not(0))`. Schoolbook on the four 64-bit limbs, so no MulMod against 2^256 − 1.
func FullMul(x, y *uint256.Int) (hi, lo uint256.Int) {
	var p [8]uint64
	for i := range 4 {
		var carry uint64
		for j := range 4 {
			h, l := bits.Mul64(x[i], y[j])
			var c uint64
			l, c = bits.Add64(l, p[i+j], 0)
			h += c
			l, c = bits.Add64(l, carry, 0)
			h += c
			p[i+j] = l
			carry = h
		}
		p[i+4] = carry
	}
	lo = uint256.Int{p[0], p[1], p[2], p[3]}
	hi = uint256.Int{p[4], p[5], p[6], p[7]}
	return hi, lo
}
