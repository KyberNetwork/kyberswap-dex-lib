package fixedpoint

import (
	"github.com/holiman/uint256"
)

// The roots are ported from their assembly word for word (EVM semantics: div by zero is 0, add and mul wrap),
// so the answer is the one the bytecode computes, whatever the proof of its rounding says.

// gtU reports x > c (the assembly's lt(c, x)) as 0 or 1.
func gtU(x *uint256.Int, c *uint256.Int) uint {
	if x.Gt(c) {
		return 1
	}
	return 0
}

var (
	mask136 = maskBits(136)
	mask128 = maskBits(128)
	mask72  = maskBits(72)
	mask64  = maskBits(64)
	mask40  = maskBits(40)
	mask32  = maskBits(32)
	mask24  = maskBits(24)
	mask16  = maskBits(16)
	mask8   = maskBits(8)
	mask4   = maskBits(4)
)

func maskBits(n uint) uint256.Int {
	var z uint256.Int
	z.SetOne()
	z.Lsh(&z, n)
	z.SubUint64(&z, 1)
	return z
}

// Sqrt is floor(√x).
//
// port of FixedPointMathLib.sqrt.
func Sqrt(x *uint256.Int) (z uint256.Int) {
	// r := shl(7, lt(0xff…ff (136 bits), x)), then the 72-, 40- and 24-bit steps
	r := gtU(x, &mask136) << 7
	var t uint256.Int
	t.Rsh(x, r)
	r |= gtU(&t, &mask72) << 6
	t.Rsh(x, r)
	r |= gtU(&t, &mask40) << 5
	t.Rsh(x, r)
	r |= gtU(&t, &mask24) << 4
	// z := shl(shr(1, r), 181)
	z.SetUint64(181)
	z.Lsh(&z, r>>1)
	// z := shr(18, mul(z, add(shr(r, x), 65536)))
	t.Rsh(x, r)
	t.AddUint64(&t, 65536)
	z.Mul(&z, &t)
	z.Rsh(&z, 18)
	// seven Babylonian steps: z := shr(1, add(z, div(x, z)))
	for range 7 {
		t.Div(x, &z)
		z.Add(&z, &t)
		z.Rsh(&z, 1)
	}
	// z := sub(z, lt(div(x, z), z))
	t.Div(x, &z)
	if t.Lt(&z) {
		z.SubUint64(&z, 1)
	}
	return z
}

// Cbrt is floor(∛x).
//
// port of FixedPointMathLib.cbrt.
func Cbrt(x *uint256.Int) (z uint256.Int) {
	r := gtU(x, &mask128) << 7
	var t uint256.Int
	t.Rsh(x, r)
	r |= gtU(&t, &mask64) << 6
	t.Rsh(x, r)
	r |= gtU(&t, &mask32) << 5
	t.Rsh(x, r)
	r |= gtU(&t, &mask16) << 4
	t.Rsh(x, r)
	r |= gtU(&t, &mask8) << 3
	// z := div(shl(div(r, 3), shl(lt(0xf, shr(r, x)), 0xf)), xor(7, mod(r, 3)))
	t.Rsh(x, r)
	z.SetUint64(0xf)
	z.Lsh(&z, gtU(&t, &mask4))
	z.Lsh(&z, r/3)
	z.Div(&z, uint256.NewInt(uint64(7^(r%3))))
	// seven Newton steps: z := div(add(add(div(x, mul(z, z)), z), z), 3)
	var zz uint256.Int
	three := uint256.NewInt(3)
	for range 7 {
		zz.Mul(&z, &z)
		t.Div(x, &zz)
		t.Add(&t, &z)
		t.Add(&t, &z)
		z.Div(&t, three)
	}
	// z := sub(z, lt(div(x, mul(z, z)), z))
	zz.Mul(&z, &z)
	t.Div(x, &zz)
	if t.Lt(&z) {
		z.SubUint64(&z, 1)
	}
	return z
}
