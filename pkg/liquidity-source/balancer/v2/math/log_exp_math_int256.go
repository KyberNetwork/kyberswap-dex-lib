package math

import (
	"math/big"

	"github.com/holiman/uint256"
)

// pow, exp, ln and ln36 are Pow's math, Exp, _ln and _ln_36, on int256 in two's complement in a uint256, as the
// contract runs it. Within Pow's bounds on x and y every intermediate value fits in 255 bits, so each result is the
// big.Int one, bit for bit: division truncates toward zero (SDiv, as big.Int's Quo) and the remainder takes the
// dividend's sign (SMod, as big.Int's Rem).

type logExpConsts struct {
	one18, one20, one36, ln36Lower, ln36Upper, minExp, maxExp uint256.Int
	a0Times1e18, a1Times1e18                                  uint256.Int
	x, a                                                      [12]uint256.Int
}

// lec is LogExpMath's constants as int256, set once LogExpMath is.
var lec *logExpConsts

func newLogExpConsts(l *logExpMath) *logExpConsts {
	c := &logExpConsts{}
	set := func(z *uint256.Int, b *big.Int) {
		if z.SetFromBig(b) { // a negative b comes out in two's complement; this is only above 256 bits
			panic("logExpConsts: constant above 256 bits")
		}
	}
	set(&c.one18, l.ONE_18)
	set(&c.one20, l.ONE_20)
	set(&c.one36, l.ONE_36)
	set(&c.ln36Lower, l.LN_36_LOWER_BOUND)
	set(&c.ln36Upper, l.LN_36_UPPER_BOUND)
	set(&c.minExp, l.MIN_NATURAL_EXPONENT)
	set(&c.maxExp, l.MAX_NATURAL_EXPONENT)
	for i, xa := range [12][2]*big.Int{{l.x0, l.a0}, {l.x1, l.a1}, {l.x2, l.a2}, {l.x3, l.a3}, {l.x4, l.a4},
		{l.x5, l.a5}, {l.x6, l.a6}, {l.x7, l.a7}, {l.x8, l.a8}, {l.x9, l.a9}, {l.x10, l.a10}, {l.x11, l.a11}} {
		set(&c.x[i], xa[0])
		set(&c.a[i], xa[1])
	}
	c.a0Times1e18.Mul(&c.a[0], &c.one18)
	c.a1Times1e18.Mul(&c.a[1], &c.one18)
	return c
}

func isNeg(x *uint256.Int) bool { return x[3]>>63 != 0 }

// pow is Pow's result for x in (0, 2^255) and y in (0, MILD_EXPONENT_BOUND).
func (c *logExpConsts) pow(x, y *uint256.Int) (*uint256.Int, error) {
	var logXTimesY, t uint256.Int
	if c.ln36Lower.Lt(x) && x.Lt(&c.ln36Upper) {
		ln36X := c.ln36(x)
		logXTimesY.SDiv(&ln36X, &c.one18)
		logXTimesY.Mul(&logXTimesY, y)
		t.SMod(&ln36X, &c.one18)
		t.Mul(&t, y)
		t.SDiv(&t, &c.one18)
		logXTimesY.Add(&logXTimesY, &t)
	} else {
		lnX := c.ln(x)
		logXTimesY.Mul(&lnX, y)
	}
	logXTimesY.SDiv(&logXTimesY, &c.one18)
	if logXTimesY.Slt(&c.minExp) || logXTimesY.Sgt(&c.maxExp) {
		return nil, ErrProductOutOfBounds
	}
	result, err := c.exp(&logXTimesY)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// exp is Exp.
func (c *logExpConsts) exp(x *uint256.Int) (uint256.Int, error) {
	if x.Slt(&c.minExp) || x.Sgt(&c.maxExp) {
		return uint256.Int{}, ErrInvalidExponent
	}
	if isNeg(x) {
		var negX, r uint256.Int
		negX.Neg(x)
		negativeXExp, err := c.exp(&negX)
		if err != nil {
			return uint256.Int{}, err
		}
		r.Mul(&c.one18, &c.one18)
		return *r.SDiv(&r, &negativeXExp), nil
	}

	// x is in [0, MAX_NATURAL_EXPONENT] from here on, and every value below is non-negative
	var xx, firstAN, product, t uint256.Int
	xx.Set(x)
	if !xx.Lt(&c.x[0]) {
		xx.Sub(&xx, &c.x[0])
		firstAN.Set(&c.a[0])
	} else if !xx.Lt(&c.x[1]) {
		xx.Sub(&xx, &c.x[1])
		firstAN.Set(&c.a[1])
	} else {
		firstAN.SetOne()
	}

	xx.Mul(&xx, t.SetUint64(100))
	product.Set(&c.one20)
	for i := 2; i <= 9; i++ {
		if !xx.Lt(&c.x[i]) {
			xx.Sub(&xx, &c.x[i])
			product.Mul(&product, &c.a[i])
			product.Div(&product, &c.one20)
		}
	}

	var seriesSum, term uint256.Int
	seriesSum.Set(&c.one20)
	term.Set(&xx)
	seriesSum.Add(&seriesSum, &term)
	for k := uint64(2); k <= 12; k++ {
		term.Mul(&term, &xx)
		term.Div(&term, &c.one20)
		term.Div(&term, t.SetUint64(k))
		seriesSum.Add(&seriesSum, &term)
	}

	product.Mul(&product, &seriesSum)
	product.Div(&product, &c.one20)
	product.Mul(&product, &firstAN)
	return *product.Div(&product, t.SetUint64(100)), nil
}

// ln36 is _ln_36 for x in (LN_36_LOWER_BOUND, LN_36_UPPER_BOUND).
func (c *logExpConsts) ln36(x *uint256.Int) uint256.Int {
	var xx, z, zSquared, num, seriesSum, t, d uint256.Int
	xx.Mul(x, &c.one18)

	z.Sub(&xx, &c.one36)
	z.Mul(&z, &c.one36)
	d.Add(&xx, &c.one36)
	z.SDiv(&z, &d)
	zSquared.Mul(&z, &z)
	zSquared.SDiv(&zSquared, &c.one36)

	num.Set(&z)
	seriesSum.Set(&num)
	for k := uint64(3); k <= 15; k += 2 {
		num.Mul(&num, &zSquared)
		num.SDiv(&num, &c.one36)
		t.SDiv(&num, d.SetUint64(k))
		seriesSum.Add(&seriesSum, &t)
	}
	return *seriesSum.Mul(&seriesSum, t.SetUint64(2))
}

// ln is _ln for a in (0, 2^255).
func (c *logExpConsts) ln(a *uint256.Int) uint256.Int {
	if a.Lt(&c.one18) {
		var inv uint256.Int
		inv.Mul(&c.one18, &c.one18)
		inv.Div(&inv, a)
		r := c.ln(&inv)
		return *r.Neg(&r)
	}

	var aa, sum, z, zSquared, num, seriesSum, t, d uint256.Int
	aa.Set(a)
	if !aa.Lt(&c.a0Times1e18) {
		aa.Div(&aa, &c.a[0])
		sum.Add(&sum, &c.x[0])
	}
	if !aa.Lt(&c.a1Times1e18) {
		aa.Div(&aa, &c.a[1])
		sum.Add(&sum, &c.x[1])
	}

	sum.Mul(&sum, t.SetUint64(100))
	aa.Mul(&aa, t.SetUint64(100))

	for i := 2; i <= 11; i++ {
		if !aa.Lt(&c.a[i]) {
			aa.Mul(&aa, &c.one20)
			aa.Div(&aa, &c.a[i])
			sum.Add(&sum, &c.x[i])
		}
	}

	z.Sub(&aa, &c.one20)
	z.Mul(&z, &c.one20)
	d.Add(&aa, &c.one20)
	z.SDiv(&z, &d)
	zSquared.Mul(&z, &z)
	zSquared.SDiv(&zSquared, &c.one20)

	num.Set(&z)
	seriesSum.Set(&num)
	for k := uint64(3); k <= 11; k += 2 {
		num.Mul(&num, &zSquared)
		num.SDiv(&num, &c.one20)
		t.SDiv(&num, d.SetUint64(k))
		seriesSum.Add(&seriesSum, &t)
	}
	seriesSum.Mul(&seriesSum, t.SetUint64(2))

	sum.Add(&sum, &seriesSum)
	return *sum.SDiv(&sum, t.SetUint64(100))
}
