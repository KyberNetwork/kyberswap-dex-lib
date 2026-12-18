package forteamm

import (
	"errors"
	"math/bits"

	"github.com/holiman/uint256"
)

// Port of Forte's Float128 library (decimal packed float, lib/float128/src/Float128.sol) as
// deployed on the ALTBC pools. Layout: bits 0-239 mantissa, 240 sign, 241 L flag (72 digit
// mantissa, else 38), 242-255 biased exponent (offset 8192). Arithmetic mirrors the EVM
// (wrapping uint256) so that edge cases behave like the contract.

const (
	zeroOffset   = 8192
	maxExponent  = -18
	digitsM      = 38
	digitsL      = 72
	digitDiffLM  = 34
	exponentBit  = 242
	minExpFields = 2 * digitsM // 76: lowest legal biased exponent
)

var (
	errFloatCorruptedZero = errors.New("float128: corrupted zero")
	errFloatUnnormalized  = errors.New("float128: unnormalized float")
	errFloatUnderflow     = errors.New("float128: underflow")
	errFloatOverflow      = errors.New("float128: overflow")
	errFloatDivByZero     = errors.New("float128: division by zero")
	errFloatSqrtNegative  = errors.New("float128: squareroot of negative")
	errFloatNegative      = errors.New("float128: negative value")

	pow10Table [78]uint256.Int

	mMin, mMax, lMin, lMax, max75, max76 uint256.Int
	e34, e35, e38, e4, e3, e37, e71, e72 *uint256.Int
	ten                                  = uint256.NewInt(10)

	// Float2 is 2 encoded as a packed float.
	float2 = fromParts(false, false, zeroOffset-37, "20000000000000000000000000000000000000")
	// float1 is 1 encoded as a packed float.
	float1 = fromParts(false, false, zeroOffset-37, "10000000000000000000000000000000000000")
)

func init() {
	pow10Table[0].SetOne()
	for i := 1; i < len(pow10Table); i++ {
		pow10Table[i].Mul(&pow10Table[i-1], ten)
	}
	mMin, mMax = pow10Table[37], *new(uint256.Int).Sub(&pow10Table[38], uint256.NewInt(1))
	lMin, lMax = pow10Table[71], *new(uint256.Int).Sub(&pow10Table[72], uint256.NewInt(1))
	max75 = *new(uint256.Int).Sub(&pow10Table[75], uint256.NewInt(1))
	max76 = *new(uint256.Int).Sub(&pow10Table[76], uint256.NewInt(1))
	e34, e35, e38, e4, e3, e37, e71, e72 = &pow10Table[34], &pow10Table[35], &pow10Table[38], &pow10Table[4],
		&pow10Table[3], &pow10Table[37], &pow10Table[71], &pow10Table[72]
}

func fromParts(neg, l bool, exp int64, man string) uint256.Int {
	m := uint256.MustFromDecimal(man)
	return pack(neg, l, exp, *m)
}

// pow10 is 10**n mod 2**256, like the EVM EXP opcode.
func pow10(n int64) uint256.Int {
	if n >= 0 && n < int64(len(pow10Table)) {
		return pow10Table[n]
	}
	var r uint256.Int
	r.Exp(ten, uint256.NewInt(uint64(n)))
	return r
}

func unpack(f *uint256.Int) (neg, l bool, exp int64, man uint256.Int) {
	neg = f[3]>>48&1 != 0
	l = f[3]>>49&1 != 0
	exp = int64(f[3] >> 50)
	man = uint256.Int{f[0], f[1], f[2], f[3] & (1<<48 - 1)}
	return
}

func pack(neg, l bool, exp int64, man uint256.Int) uint256.Int {
	r := uint256.Int{man[0], man[1], man[2], man[3] & (1<<48 - 1)}
	if neg {
		r[3] |= 1 << 48
	}
	if l {
		r[3] |= 1 << 49
	}
	r[3] |= uint64(exp) << 50
	return r
}

func validMan(l bool, m *uint256.Int) bool {
	if l {
		return m.Cmp(&lMin) >= 0 && m.Cmp(&lMax) <= 0
	}
	return m.Cmp(&mMin) >= 0 && m.Cmp(&mMax) <= 0
}

func isM(m *uint256.Int) bool { return m.Cmp(&mMin) >= 0 && m.Cmp(&mMax) <= 0 }
func isL(m *uint256.Int) bool { return m.Cmp(&lMin) >= 0 && m.Cmp(&lMax) <= 0 }

// numDigits is Float128.findNumberOfDigits.
func numDigits(x *uint256.Int) int64 {
	if x.IsZero() {
		return 0
	}
	n := int64(1)
	for i := 1; i < len(pow10Table); i++ {
		if x.Cmp(&pow10Table[i]) < 0 {
			return n
		}
		n++
	}
	return n
}

func fAdd(a, b *uint256.Int) (uint256.Int, error) {
	if a.IsZero() {
		return *b, nil
	}
	if b.IsZero() {
		return *a, nil
	}
	aNeg, aL, aExp, aMan := unpack(a)
	bNeg, bL, bExp, bMan := unpack(b)
	isSub := aNeg != bNeg
	if aMan.IsZero() || bMan.IsZero() {
		return uint256.Int{}, errFloatCorruptedZero
	}
	if !validMan(aL, &aMan) || !validMan(bL, &bMan) {
		return uint256.Int{}, errFloatUnnormalized
	}
	if aExp < minExpFields || bExp < minExpFields {
		return uint256.Int{}, errFloatUnderflow
	}
	if !isSub && (aExp > 2*zeroOffset-minExpFields || bExp > 2*zeroOffset-minExpFields) {
		return uint256.Int{}, errFloatOverflow
	}
	if !aL {
		aMan.Mul(&aMan, e34)
		aExp -= digitDiffLM
	}
	if !bL {
		bMan.Mul(&bMan, e34)
		bExp -= digitDiffLM
	}
	var rExp int64
	switch {
	case aExp > bExp:
		rExp = aExp - 4
		if adj := rExp - bExp; adj < 0 {
			p := pow10(-adj)
			bMan.Mul(&bMan, &p)
		} else {
			p := pow10(adj)
			bMan.SDiv(&bMan, &p)
		}
		aMan.Mul(&aMan, e4)
	case bExp > aExp:
		rExp = bExp - 4
		if adj := rExp - aExp; adj < 0 {
			p := pow10(-adj)
			aMan.Mul(&aMan, &p)
		} else {
			p := pow10(adj)
			aMan.SDiv(&aMan, &p)
		}
		bMan.Mul(&bMan, e4)
	default:
		aMan.Mul(&aMan, e4)
		bMan.Mul(&bMan, e4)
		rExp = aExp - 4
	}
	if bNeg {
		bMan.Neg(&bMan)
	}
	if aNeg {
		aMan.Neg(&aMan)
	}
	var sum uint256.Int
	sum.Add(&aMan, &bMan)
	rNeg, rL := false, false
	if sum[3]>>63 != 0 {
		rNeg = true
		sum.Neg(&sum)
	}
	if sum.IsZero() {
		return uint256.Int{}, nil
	}
	if isSub {
		if !(isM(&sum) || isL(&sum)) {
			red := numDigits(&sum) - digitsM
			if maxExponent < rExp-zeroOffset+red {
				red -= digitDiffLM
				rL = true
			}
			if red < 0 {
				p := pow10(-red)
				sum.Mul(&sum, &p)
				rExp -= -red
			} else {
				p := pow10(red)
				sum.Div(&sum, &p)
				rExp += red
			}
		} else if sum.Cmp(&lMin) >= 0 && rExp < zeroOffset-18-digitDiffLM {
			sum.SDiv(&sum, e34)
			rExp += digitDiffLM
		}
	} else {
		gt76 := int64(0)
		if sum.Cmp(&max76) > 0 {
			gt76 = 1
		}
		if rExp <= zeroOffset+maxExponent-digitsM-gt76 {
			sum.Div(&sum, e38)
			rExp += digitsM
		} else {
			sum.Div(&sum, e4)
			rExp += 4
			rL = true
		}
		if sum.Cmp(&lMax) > 0 || (sum.Cmp(&lMin) < 0 && sum.Cmp(&mMax) > 0) {
			sum.Div(&sum, ten)
			rExp++
		}
	}
	return pack(rNeg, rL, rExp, sum), nil
}

func fNeg(b *uint256.Int) uint256.Int {
	r := *b
	if !r.IsZero() {
		r[3] ^= 1 << 48
	}
	return r
}

func fSub(a, b *uint256.Int) (uint256.Int, error) {
	nb := fNeg(b)
	return fAdd(a, &nb)
}

func fMul(a, b *uint256.Int) (uint256.Int, error) {
	if a.IsZero() || b.IsZero() {
		return uint256.Int{}, nil
	}
	aNeg, aL, aExp, aMan := unpack(a)
	bNeg, bL, bExp, bMan := unpack(b)
	lOp := aL || bL
	if aMan.IsZero() || bMan.IsZero() {
		return uint256.Int{}, errFloatCorruptedZero
	}
	if !validMan(aL, &aMan) || !validMan(bL, &bMan) {
		return uint256.Int{}, errFloatUnnormalized
	}
	if aExp < minExpFields || bExp < minExpFields || aExp+bExp < zeroOffset+minExpFields {
		return uint256.Int{}, errFloatUnderflow
	}
	if aExp+bExp > 3*zeroOffset-minExpFields {
		return uint256.Int{}, errFloatOverflow
	}
	var rMan uint256.Int
	var rExp int64
	if lOp {
		if !aL {
			aMan.Mul(&aMan, e34)
			aExp -= digitDiffLM
		}
		if !bL {
			bMan.Mul(&bMan, e34)
			bExp -= digitDiffLM
		}
		rExp = aExp + bExp - zeroOffset
		// aMan, bMan < 1e72 so the product < 1e144 and the quotient < 1e73 fits.
		rMan.MulDivOverflow(&aMan, &bMan, &lMin)
		rExp += 71
		extra := int64(0)
		if rMan.Cmp(&lMax) > 0 {
			extra = 1
		}
		maxExp := zeroOffset + maxExponent - digitDiffLM - extra
		lOp = rExp > maxExp
		if lOp && extra == 1 {
			rMan.Div(&rMan, ten)
			rExp++
		}
		if !lOp {
			if extra == 1 {
				rMan.Div(&rMan, e35)
				rExp += 35
			} else {
				rMan.Div(&rMan, e34)
				rExp += 34
			}
		}
	} else {
		rMan.Mul(&aMan, &bMan) // < 1e76
		rExp = aExp + bExp - zeroOffset
		is76 := rMan.Cmp(&max75) > 0
		maxExp := int64(zeroOffset + maxExponent - digitDiffLM - 4)
		if !is76 {
			maxExp++
		}
		lOp = rExp > maxExp
		switch {
		case is76 && lOp:
			rMan.Div(&rMan, e4)
			rExp += 4
		case is76:
			rMan.Div(&rMan, e38)
			rExp += digitsM
		case lOp:
			rMan.Div(&rMan, e3)
			rExp += 3
		default:
			rMan.Div(&rMan, e37)
			rExp += 37
		}
	}
	return pack(aNeg != bNeg, lOp, rExp, rMan), nil
}

func fDiv(a, b *uint256.Int) (uint256.Int, error) {
	if b.IsZero() {
		return uint256.Int{}, errFloatDivByZero
	}
	if a.IsZero() {
		return *a, nil
	}
	aNeg, aL, aExp, aMan := unpack(a)
	bNeg, bL, bExp, bMan := unpack(b)
	if aMan.IsZero() || bMan.IsZero() {
		return uint256.Int{}, errFloatCorruptedZero
	}
	if !validMan(aL, &aMan) || !validMan(bL, &bMan) {
		return uint256.Int{}, errFloatUnnormalized
	}
	if aExp < minExpFields || bExp < minExpFields || aExp-bExp < 2*minExpFields-zeroOffset {
		return uint256.Int{}, errFloatUnderflow
	}
	if aExp-bExp > zeroOffset-minExpFields {
		return uint256.Int{}, errFloatOverflow
	}
	lOp := aL || bL || (aExp-zeroOffset-digitsM-(bExp-zeroOffset)+1) > maxExponent
	var rMan uint256.Int
	var rExp int64
	if lOp {
		if !aL {
			aMan.Mul(&aMan, e34)
			aExp -= digitDiffLM
		}
		if !bL {
			bMan.Mul(&bMan, e34)
			bExp -= digitDiffLM
		}
		aExp -= digitsL
		// aMan < 1e72, bMan >= 1e71: quotient < 1e73 fits.
		rMan.MulDivOverflow(&aMan, e72, &bMan)
	} else {
		aMan.Mul(&aMan, e38)
		aExp -= digitsM
		rMan.Div(&aMan, &bMan)
	}
	rExp = aExp + zeroOffset - bExp
	if !lOp {
		if rMan.Cmp(&mMax) > 0 {
			rExp++
			rMan.Div(&rMan, ten)
		}
	} else {
		extra := int64(0)
		if rMan.Cmp(&lMax) > 0 {
			extra = 1
		}
		maxExp := zeroOffset + maxExponent - digitDiffLM - extra
		lOp = rExp > maxExp
		if lOp && extra == 1 {
			rExp++
			rMan.Div(&rMan, ten)
		}
		if !lOp {
			if extra == 1 {
				rExp += 35
				rMan.Div(&rMan, e35)
			} else {
				rExp += 34
				rMan.Div(&rMan, e34)
			}
		}
	}
	return pack(aNeg != bNeg, lOp, rExp, rMan), nil
}

// sqrt512 is the floor square root of hi*2^256+lo (Uint512.sqrt512 returns the exact floor).
func sqrt512(lo, hi *uint256.Int) uint256.Int {
	// Bit-by-bit restoring method on 512-bit value: simple and exact.
	var x [8]uint64
	copy(x[:4], lo[:])
	copy(x[4:], hi[:])
	var rem [9]uint64 // remainder
	var root [4]uint64
	for i := 255; i >= 0; i-- {
		// rem = rem<<2 | next two bits of x
		var carry uint64
		for j := 0; j < 9; j++ {
			nc := rem[j] >> 62
			rem[j] = rem[j]<<2 | carry
			carry = nc
		}
		pos := uint(2 * i)
		rem[0] |= (x[pos/64] >> (pos % 64)) & 3
		// trial = root<<2 | 1
		var trial [9]uint64
		carry = 0
		for j := 0; j < 4; j++ {
			trial[j] = root[j]<<2 | carry
			carry = root[j] >> 62
		}
		trial[4] = carry
		trial[0] |= 1
		// root <<= 1
		carry = 0
		for j := 0; j < 4; j++ {
			nc := root[j] >> 63
			root[j] = root[j]<<1 | carry
			carry = nc
		}
		if cmp9(&rem, &trial) >= 0 {
			var borrow uint64
			for j := 0; j < 9; j++ {
				rem[j], borrow = bits.Sub64(rem[j], trial[j], borrow)
			}
			root[0] |= 1
		}
	}
	return uint256.Int(root)
}

func cmp9(a, b *[9]uint64) int {
	for i := 8; i >= 0; i-- {
		if a[i] != b[i] {
			if a[i] > b[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

func fSqrt(a *uint256.Int) (uint256.Int, error) {
	if a.IsZero() {
		return *a, nil
	}
	aNeg, aL, aExp, aMan := unpack(a)
	if aNeg {
		return uint256.Int{}, errFloatSqrtNegative
	}
	if aMan.IsZero() {
		return uint256.Int{}, errFloatCorruptedZero
	}
	if !validMan(aL, &aMan) {
		return uint256.Int{}, errFloatUnnormalized
	}
	if (aL && aExp > zeroOffset-(digitDiffLM-1)) || (!aL && aExp > zeroOffset-(digitsM/2-1)) {
		if !aL {
			aMan.Mul(&aMan, e34)
			aExp -= digitDiffLM
		}
		aExp -= zeroOffset
		if aExp%2 != 0 {
			aMan.Mul(&aMan, ten)
			aExp--
		}
		var hi, lo uint256.Int
		hi, lo = mul512(&aMan, e72)
		rMan := sqrt512(&lo, &hi)
		rExp := (aExp - digitsL) / 2
		lRes := true
		if rMan.Cmp(&lMax) > 0 {
			rMan.Div(&rMan, ten)
			rExp++
		}
		if rExp <= maxExponent-digitDiffLM {
			rMan.Div(&rMan, e34)
			rExp += digitDiffLM
			lRes = false
		}
		rExp += zeroOffset
		return pack(false, lRes, rExp, rMan), nil
	}
	var x uint256.Int
	switch {
	case aExp%2 == 0 && aL:
		x.Mul(&aMan, e4)
		aExp -= 4
	case aExp%2 == 0:
		x.Mul(&aMan, e38)
		aExp -= digitsM
	case aL:
		x.Mul(&aMan, &pow10Table[5])
		aExp -= 5
	default:
		x.Mul(&aMan, &pow10Table[39])
		aExp -= 39
	}
	// initial power of two guess, as in the contract
	var s, xAux uint256.Int
	s.SetOne()
	xAux = x
	for _, st := range [...]uint{128, 64, 32, 16, 8, 4} {
		if xAux.Cmp(new(uint256.Int).Lsh(uint256.NewInt(1), st)) >= 0 {
			xAux.Rsh(&xAux, st)
			s.Lsh(&s, st/2)
		}
	}
	if xAux.Cmp(uint256.NewInt(4)) >= 0 {
		s.Lsh(&s, 1)
	}
	var t uint256.Int
	for i := 0; i < 7; i++ {
		t.Div(&x, &s)
		t.Add(&t, &s)
		s.Rsh(&t, 1)
	}
	t.Div(&x, &s)
	if s.Cmp(&t) >= 0 {
		s = t
	}
	rExp := (aExp-zeroOffset)/2 + zeroOffset
	if s.Cmp(&mMax) > 0 {
		rExp++
		s.Div(&s, ten)
	}
	return pack(false, false, rExp&(1<<14-1), s), nil
}

func mul512(a, b *uint256.Int) (hi, lo uint256.Int) {
	var p [8]uint64
	for i := 0; i < 4; i++ {
		var carry uint64
		for j := 0; j < 4; j++ {
			h, l := bits.Mul64(a[i], b[j])
			var c1, c2 uint64
			l, c1 = bits.Add64(l, p[i+j], 0)
			l, c2 = bits.Add64(l, carry, 0)
			p[i+j] = l
			carry = h + c1 + c2
		}
		p[i+4] += carry
	}
	return uint256.Int{p[4], p[5], p[6], p[7]}, uint256.Int{p[0], p[1], p[2], p[3]}
}

// fCmp orders a and b like the contract's lt/gt (0 equal, -1 a<b, 1 a>b).
func fCmp(a, b *uint256.Int) int {
	if *a == *b {
		return 0
	}
	aZ, bZ := a.IsZero(), b.IsZero()
	aNeg, aL, aExp, aMan := unpack(a)
	bNeg, bL, bExp, bMan := unpack(b)
	switch {
	case aZ:
		if bNeg {
			return 1
		}
		return -1
	case bZ:
		if aNeg {
			return -1
		}
		return 1
	}
	if !aL {
		aMan.Mul(&aMan, e34)
		aExp -= digitDiffLM
	}
	if !bL {
		bMan.Mul(&bMan, e34)
		bExp -= digitDiffLM
	}
	if aNeg != bNeg {
		if aNeg {
			return -1
		}
		return 1
	}
	r := 0
	switch {
	case aExp < bExp:
		r = -1
	case aExp > bExp:
		r = 1
	default:
		r = aMan.Cmp(&bMan)
	}
	if aNeg {
		r = -r
	}
	return r
}

func fLt(a, b *uint256.Int) bool { return fCmp(a, b) < 0 }
func fGt(a, b *uint256.Int) bool { return fCmp(a, b) > 0 }

// toFloat is Float128.toPackedFloat(mantissa, exponent) for mantissa >= 0.
func toFloat(mantissa *uint256.Int, exponent int64) (uint256.Int, error) {
	if mantissa.IsZero() {
		return uint256.Int{}, nil
	}
	if exponent < minExpFields-zeroOffset {
		return uint256.Int{}, errFloatUnderflow
	}
	m, l := *mantissa, false
	switch {
	case !(isM(&m) || isL(&m)):
		mm := numDigits(&m) - digitsM
		if mm >= 0 || maxExponent < exponent+mm {
			mm -= digitDiffLM
			l = true
		}
		exponent += mm
		if mm < 0 {
			p := pow10(-mm)
			m.Mul(&m, &p)
		} else {
			p := pow10(mm)
			m.Div(&m, &p)
		}
	case isM(&m) && exponent > maxExponent:
		m.Mul(&m, e34)
		exponent -= digitDiffLM
		l = true
	case isL(&m):
		l = true
	}
	return pack(false, l, exponent+zeroOffset, m), nil
}

// toDecimals is MathLibs.convertpackedFloatToSpecificDecimals followed by toUint256.
func toDecimals(f *uint256.Int, decimals int64) (uint256.Int, error) {
	if f.IsZero() {
		return uint256.Int{}, nil
	}
	neg, _, exp, man := unpack(f)
	if neg {
		return uint256.Int{}, errFloatNegative
	}
	exponent := -(exp - zeroOffset)
	if exponent > decimals {
		diff := exponent - decimals
		if diff > 77 {
			return uint256.Int{}, errFloatOverflow
		}
		man.Div(&man, &pow10Table[diff])
		return man, nil
	}
	diff := decimals - exponent
	if diff > 77 {
		return uint256.Int{}, errFloatOverflow
	}
	if _, o := man.MulOverflow(&man, &pow10Table[diff]); o || man[3]>>63 != 0 {
		return uint256.Int{}, errFloatOverflow
	}
	return man, nil
}
