// Ported from lunarbase-v2-math 0.1.0, Copyright (c) 2026 LunarBase.
// SPDX-License-Identifier: MIT

package lunarbasev2

import (
	"errors"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// number is a signed word. All operations return a new value. The curve
// uses Q192 values and base inventory in Q96 token atoms. Multiplications
// before division need 512 bits, including when both operands fit in Q192.
type number struct{ v uint256.Int }

var (
	zero           number
	one            = n(1)
	two            = n(2)
	ppm            = n(1_000_000)
	wad            = number{*big256.BONE}
	atom           = number{*big256.U2Pow96}
	q              = number{*big256.U2Pow192}
	maxBase        = atom.sub(one)
	maxCash        = number{*big256.UMaxU128}
	valueDenom     = wad.mul(atom)
	wadPPM         = wad.mul(ppm)
	errDomain      = errors.New("lunarbase-v2: arithmetic outside model domain")
	errUnavailable = errors.New("lunarbase-v2: quote unavailable")
)

// Arithmetic failures unwind only the current calculation, as a revert does
// on Core. Never turn an unrelated Go panic into a successful quote.
func catchDomain(err *error) {
	if r := recover(); r != nil {
		if r != errDomain {
			panic(r)
		}
		*err = errDomain
	}
}
func check(ok bool) {
	if !ok {
		panic(errDomain)
	}
}
func n(x uint64) number             { return number{uint256.Int{x}} }
func unsigned(v uint256.Int) number { check(v.Sign() >= 0); return number{v} }
func (x number) neg() number {
	var z number
	z.v.Neg(&x.v)
	check(x == zero || x != z)
	return z
}
func (x number) abs() number {
	if x.v.Sign() < 0 {
		return x.neg()
	}
	return x
}
func (x number) lt(y number) bool { return x.v.Slt(&y.v) }
func (x number) min(y number) number {
	if x.lt(y) {
		return x
	}
	return y
}
func (x number) max(y number) number {
	if x.lt(y) {
		return y
	}
	return x
}
func (x number) add(y number) number {
	var z number
	z.v.Add(&x.v, &y.v)
	check(((x.v[3]^z.v[3])&(y.v[3]^z.v[3]))>>63 == 0)
	return z
}
func (x number) sub(y number) number {
	var z number
	z.v.Sub(&x.v, &y.v)
	check(((x.v[3]^y.v[3])&(x.v[3]^z.v[3]))>>63 == 0)
	return z
}
func (x number) mul(y number) number {
	a, b := x.abs(), y.abs()
	var z number
	_, ov := z.v.MulOverflow(&a.v, &b.v)
	check(!ov && z.v.Sign() >= 0)
	if (x.v.Sign() < 0) != (y.v.Sign() < 0) {
		return z.neg()
	}
	return z
}
func (x number) div(y number) number {
	check(y != zero)
	var z number
	z.v.SDiv(&x.v, &y.v)
	return z
}
func (x number) md(y, d number) number {
	check(d.v.Sign() > 0 && x.v.Sign() >= 0 && y.v.Sign() >= 0)
	var z number
	_, ov := z.v.MulDivOverflow(&x.v, &y.v, &d.v)
	check(!ov && z.v.Sign() >= 0)
	return z
}
func (x number) up(y, d number) number {
	z := x.md(y, d)
	var r uint256.Int
	if !r.MulMod(&x.v, &y.v, &d.v).IsZero() {
		return z.add(one)
	}
	return z
}
func (x number) mulQ(y number) number {
	z := x.abs().md(y.abs(), q)
	if (x.v.Sign() < 0) != (y.v.Sign() < 0) {
		return z.neg()
	}
	return z
}
func (x number) divQ(y number) number {
	z := x.abs().md(q, y.abs())
	if (x.v.Sign() < 0) != (y.v.Sign() < 0) {
		return z.neg()
	}
	return z
}
func (x number) asRate() number { return x.mul(q).div(ppm) }

// Integer Newton iteration on x * 2^192 without materializing the product.
func (x number) sqrtQ() number {
	if x == zero {
		return zero
	}
	check(x.v.Sign() > 0)
	var root number
	root.v.Lsh(&one.v, uint((x.v.BitLen()+192+1)/2))
	for {
		next := root.add(x.md(q, root)).div(two)
		if !next.lt(root) {
			return root
		}
		root = next
	}
}
