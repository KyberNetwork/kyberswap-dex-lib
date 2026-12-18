package fixedpoint

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// expWad and lnWad run in an `unchecked` block or in assembly: every operation below wraps on the int256 word,
// `>>` of a signed value is the arithmetic shift (SAR), and `/` of signed values is SDIV.

// sdec parses a signed decimal literal into its two's-complement word.
func sdec(s string) uint256.Int {
	neg := s[0] == '-'
	if neg {
		s = s[1:]
	}
	v := uint256.MustFromDecimal(s)
	if neg {
		v.Neg(v)
	}
	return *v
}

var (
	expMinX    = sdec("-41446531673892822313")
	expMaxX    = sdec("135305999368893231589")
	fivePow18  = sdec("3814697265625")
	expLn2X96  = sdec("54916777467707473351141471128")
	twoPow95   = func() uint256.Int { var z uint256.Int; z.Lsh(uint256.NewInt(1), 95); return z }()
	expY0      = sdec("1346386616545796478920950773328")
	expY1      = sdec("57155421227552351082224309758442")
	expP0      = sdec("94201549194550492254356042504812")
	expP1      = sdec("28719021644029726153956944680412240")
	expP2Shl96 = func() uint256.Int { z := sdec("4385272521454847904659076985693276"); z.Lsh(&z, 96); return z }()
	expQ0      = sdec("2855989394907223263936484059900")
	expQ1      = sdec("50020603652535783019961831881945")
	expQ2      = sdec("533845033583426703283633433725380")
	expQ3      = sdec("3604857256930695427073651918091429")
	expQ4      = sdec("14423608567350463180887372962807573")
	expQ5      = sdec("26449188498355588339934803723976023")
	expScale   = sdec("3822833074963236453042738258902158003155416615667")
	// lnLookupIdx is lnWad's de Bruijn index table, in hex as the source writes it.
	lnLookupIdx = *uint256.MustFromHex("0x8421084210842108cc6318c6db6d54be")
)

// ExpWad is exp(x) for an int256 WAD x, as an int256 WAD (two's-complement words in and out).
//
// port of FixedPointMathLib.expWad: 0 at or below −41.446…·1e18, ExpOverflow() at or
// above 135.305…·1e18.
func ExpWad(x *uint256.Int) (r uint256.Int) {
	// if (x <= -41446531673892822313) return r;
	if !x.Sgt(&expMinX) {
		return r
	}
	// if iszero(slt(x, 135305999368893231589)) revert ExpOverflow()
	if !x.Slt(&expMaxX) {
		revert.Throw(revert.ErrExpOverflow)
	}
	// x = (x << 78) / 5 ** 18;
	var xx uint256.Int
	xx.Lsh(x, 78)
	xx = sdiv(&xx, &fivePow18)
	// int256 k = ((x << 96) / 54916777467707473351141471128 + 2 ** 95) >> 96;
	var k uint256.Int
	k.Lsh(&xx, 96)
	k = sdiv(&k, &expLn2X96)
	k.Add(&k, &twoPow95)
	k.SRsh(&k, 96)
	// x = x - k * 54916777467707473351141471128;
	var t uint256.Int
	t.Mul(&k, &expLn2X96)
	xx.Sub(&xx, &t)
	// int256 y = x + 1346386616545796478920950773328;
	var y uint256.Int
	y.Add(&xx, &expY0)
	// y = ((y * x) >> 96) + 57155421227552351082224309758442;
	y.Mul(&y, &xx)
	y.SRsh(&y, 96)
	y.Add(&y, &expY1)
	// int256 p = y + x - 94201549194550492254356042504812;
	var p uint256.Int
	p.Add(&y, &xx)
	p.Sub(&p, &expP0)
	// p = ((p * y) >> 96) + 28719021644029726153956944680412240;
	p.Mul(&p, &y)
	p.SRsh(&p, 96)
	p.Add(&p, &expP1)
	// p = p * x + (4385272521454847904659076985693276 << 96);
	p.Mul(&p, &xx)
	p.Add(&p, &expP2Shl96)
	// int256 q = x - 2855989394907223263936484059900;
	var q uint256.Int
	q.Sub(&xx, &expQ0)
	// q = ((q * x) >> 96) ± …, five times
	q.Mul(&q, &xx)
	q.SRsh(&q, 96)
	q.Add(&q, &expQ1)
	q.Mul(&q, &xx)
	q.SRsh(&q, 96)
	q.Sub(&q, &expQ2)
	q.Mul(&q, &xx)
	q.SRsh(&q, 96)
	q.Add(&q, &expQ3)
	q.Mul(&q, &xx)
	q.SRsh(&q, 96)
	q.Sub(&q, &expQ4)
	q.Mul(&q, &xx)
	q.SRsh(&q, 96)
	q.Add(&q, &expQ5)
	// r := sdiv(p, q)
	r = sdiv(&p, &q)
	// r = int256((uint256(r) * 3822833074963236453042738258902158003155416615667) >> uint256(195 - k));
	r.Mul(&r, &expScale)
	var sh uint256.Int
	sh.Sub(uint256.NewInt(195), &k)
	if sh.IsUint64() && sh[0] < 256 {
		r.Rsh(&r, uint(sh[0]))
	} else {
		r.Clear()
	}
	return r
}

var (
	lnTable = *uint256.MustFromHex("0xf8f9f9faf9fdfafbf9fdfcfdfafbfcfef9fafdfafcfcfbfefafafcfbffffffff")
	lnP0    = sdec("43456485725739037958740375743393")
	lnP1    = sdec("24828157081833163892658089445524")
	lnP2    = sdec("3273285459638523848632254066296")
	lnP3    = sdec("11111509109440967052023855526967")
	lnP4    = sdec("45023709667254063763336534515857")
	lnP5    = sdec("14706773417378608786704636184526")
	lnP6Shl = func() uint256.Int { z := sdec("795164235651350426258249787498"); z.Lsh(&z, 96); return z }()
	lnQ0    = sdec("5573035233440673466300451813936")
	lnQ1    = sdec("71694874799317883764090561454958")
	lnQ2    = sdec("283447036172924575727196451306956")
	lnQ3    = sdec("401686690394027663651624208769553")
	lnQ4    = sdec("204048457590392012362485061816622")
	lnQ5    = sdec("31853899698501571402653359427138")
	lnQ6    = sdec("909429971244387300277376558375")
	lnScale = sdec("1677202110996718588342820967067443963516166")
	lnLn2   = sdec("16597577552685614221487285958193947469193820559219878177908093499208371")
	lnBase  = sdec("600920179829731861736702779321621459595472258049074101567377883020018308")
)

// evmByte is the EVM's byte(n, v) for n < 32 (lnWad masks n with 0x1f): the n-th byte of v counting from the most
// significant.
func evmByte(n uint64, v *uint256.Int) uint64 {
	var t uint256.Int
	t.Rsh(v, uint(8*(31-n)))
	return t[0] & 0xff
}

// LnWad is ln(x) for an int256 WAD x > 0, as an int256 WAD.
//
// port of FixedPointMathLib.lnWad: LnWadUndefined() when x <= 0.
func LnWad(x *uint256.Int) (r uint256.Int) {
	// r := shl(7, lt(0xff…ff (128 bits), x)), then the 64-, 32-, 16- and 8-bit steps, on x as unsigned
	rr := gtU(x, &mask128) << 7
	var t uint256.Int
	t.Rsh(x, rr)
	rr |= gtU(&t, &mask64) << 6
	t.Rsh(x, rr)
	rr |= gtU(&t, &mask32) << 5
	t.Rsh(x, rr)
	rr |= gtU(&t, &mask16) << 4
	t.Rsh(x, rr)
	rr |= gtU(&t, &mask8) << 3
	// if iszero(sgt(x, 0)) revert LnWadUndefined()
	if !x.Sgt(new(uint256.Int)) {
		revert.Throw(revert.ErrLnWadUndefined)
	}
	// r := xor(r, byte(and(0x1f, shr(shr(r, x), 0x8421…54be)), 0xf8f9…ffff))
	t.Rsh(x, rr)
	var sel uint256.Int
	if t.IsUint64() && t[0] < 256 {
		sel.Rsh(&lnLookupIdx, uint(t[0]))
	}
	rr ^= uint(evmByte(sel[0]&0x1f, &lnTable))
	// x := shr(159, shl(r, x))
	var xx uint256.Int
	xx.Lsh(x, rr)
	xx.Rsh(&xx, 159)
	// p := sub(sar(96, mul(add(P0, sar(96, mul(add(P1, sar(96, mul(add(P2, x), x))), x))), x)), P3)
	var p uint256.Int
	p.Add(&lnP2, &xx)
	p.Mul(&p, &xx)
	p.SRsh(&p, 96)
	p.Add(&lnP1, &p)
	p.Mul(&p, &xx)
	p.SRsh(&p, 96)
	p.Add(&lnP0, &p)
	p.Mul(&p, &xx)
	p.SRsh(&p, 96)
	p.Sub(&p, &lnP3)
	// p := sub(sar(96, mul(p, x)), P4); p := sub(sar(96, mul(p, x)), P5); p := sub(mul(p, x), shl(96, P6))
	p.Mul(&p, &xx)
	p.SRsh(&p, 96)
	p.Sub(&p, &lnP4)
	p.Mul(&p, &xx)
	p.SRsh(&p, 96)
	p.Sub(&p, &lnP5)
	p.Mul(&p, &xx)
	p.Sub(&p, &lnP6Shl)
	// q := add(Q0, x), then q := add(Qi, sar(96, mul(x, q))) six times
	var q uint256.Int
	q.Add(&lnQ0, &xx)
	for _, c := range [...]*uint256.Int{&lnQ1, &lnQ2, &lnQ3, &lnQ4, &lnQ5, &lnQ6} {
		q.Mul(&xx, &q)
		q.SRsh(&q, 96)
		q.Add(c, &q)
	}
	// p := sdiv(p, q); p := mul(scale, p); p := add(mul(ln2, sub(159, r)), p); p := add(base, p); r := sar(174, p)
	p = sdiv(&p, &q)
	p.Mul(&lnScale, &p)
	var k uint256.Int
	k.Sub(uint256.NewInt(159), uint256.NewInt(uint64(rr)))
	k.Mul(&lnLn2, &k)
	p.Add(&k, &p)
	p.Add(&lnBase, &p)
	r.SRsh(&p, 174)
	return r
}
