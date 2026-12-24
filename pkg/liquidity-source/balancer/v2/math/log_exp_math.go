package math

import (
	"errors"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var (
	ErrXOutOfBounds       = errors.New("X_OUT_OF_BOUNDS")
	ErrYOutOfBounds       = errors.New("Y_OUT_OF_BOUNDS")
	ErrProductOutOfBounds = errors.New("PRODUCT_OUT_OF_BOUNDS")
	ErrInvalidExponent    = errors.New("INVALID_EXPONENT")
)

// Signed values are two's complement: divide with SDiv/SMod, compare with Slt/Sgt.
var LogExpMath *logExpMath

func init() {
	one_18 := big256.TenPow(18)
	one_17 := big256.TenPow(17)

	LogExpMath = &logExpMath{
		ONE_18:               one_18,
		ONE_20:               big256.TenPow(20),
		ONE_36:               big256.TenPow(36),
		MILD_EXPONENT_BOUND:  new(uint256.Int).Div(new(uint256.Int).Exp(number.Number_2, uint256.NewInt(254)), number.TenPow(20)),
		LN_36_LOWER_BOUND:    new(uint256.Int).Sub(one_18, one_17),
		LN_36_UPPER_BOUND:    new(uint256.Int).Add(one_18, one_17),
		MIN_NATURAL_EXPONENT: new(uint256.Int).Neg(new(uint256.Int).Mul(uint256.NewInt(41), one_18)),
		MAX_NATURAL_EXPONENT: new(uint256.Int).Mul(uint256.NewInt(130), one_18),
		x0:                   uint256.MustFromDecimal("128000000000000000000"),
		a0:                   uint256.MustFromDecimal("38877084059945950922200000000000000000000000000000000000"),
		x1:                   uint256.MustFromDecimal("64000000000000000000"),
		a1:                   uint256.MustFromDecimal("6235149080811616882910000000"),
		x2:                   uint256.MustFromDecimal("3200000000000000000000"),
		a2:                   uint256.MustFromDecimal("7896296018268069516100000000000000"),
		x3:                   uint256.MustFromDecimal("1600000000000000000000"),
		a3:                   uint256.MustFromDecimal("888611052050787263676000000"),
		x4:                   uint256.MustFromDecimal("800000000000000000000"),
		a4:                   uint256.MustFromDecimal("298095798704172827474000"),
		x5:                   uint256.MustFromDecimal("400000000000000000000"),
		a5:                   uint256.MustFromDecimal("5459815003314423907810"),
		x6:                   uint256.MustFromDecimal("200000000000000000000"),
		a6:                   uint256.MustFromDecimal("738905609893065022723"),
		x7:                   uint256.MustFromDecimal("100000000000000000000"),
		a7:                   uint256.MustFromDecimal("271828182845904523536"),
		x8:                   uint256.MustFromDecimal("50000000000000000000"),
		a8:                   uint256.MustFromDecimal("164872127070012814685"),
		x9:                   uint256.MustFromDecimal("25000000000000000000"),
		a9:                   uint256.MustFromDecimal("128402541668774148407"),
		x10:                  uint256.MustFromDecimal("12500000000000000000"),
		a10:                  uint256.MustFromDecimal("113314845306682631683"),
		x11:                  uint256.MustFromDecimal("6250000000000000000"),
		a11:                  uint256.MustFromDecimal("106449445891785942956"),
	}
}

type logExpMath struct {
	ONE_18               *uint256.Int
	ONE_20               *uint256.Int
	ONE_36               *uint256.Int
	MILD_EXPONENT_BOUND  *uint256.Int
	LN_36_LOWER_BOUND    *uint256.Int
	LN_36_UPPER_BOUND    *uint256.Int
	MIN_NATURAL_EXPONENT *uint256.Int
	MAX_NATURAL_EXPONENT *uint256.Int
	x0                   *uint256.Int
	a0                   *uint256.Int
	x1                   *uint256.Int
	a1                   *uint256.Int
	x2                   *uint256.Int
	a2                   *uint256.Int
	x3                   *uint256.Int
	a3                   *uint256.Int
	x4                   *uint256.Int
	a4                   *uint256.Int
	x5                   *uint256.Int
	a5                   *uint256.Int
	x6                   *uint256.Int
	a6                   *uint256.Int
	x7                   *uint256.Int
	a7                   *uint256.Int
	x8                   *uint256.Int
	a8                   *uint256.Int
	x9                   *uint256.Int
	a9                   *uint256.Int
	x10                  *uint256.Int
	a10                  *uint256.Int
	x11                  *uint256.Int
	a11                  *uint256.Int
}

// https://github.com/balancer/balancer-v2-monorepo/blob/c7d4abbea39834e7778f9ff7999aaceb4e8aa048/pkg/solidity-utils/contracts/math/LogExpMath.sol#L93
func (l *logExpMath) Pow(x *uint256.Int, y *uint256.Int) (*uint256.Int, error) {
	if y.IsZero() {
		return number.Number_1e18, nil
	}

	if x.IsZero() {
		return number.Zero, nil
	}

	if x.Sign() < 0 {
		return nil, ErrXOutOfBounds
	}

	if y.Cmp(l.MILD_EXPONENT_BOUND) >= 0 {
		return nil, ErrYOutOfBounds
	}

	var logXTimesY, tmp uint256.Int

	if l.LN_36_LOWER_BOUND.Lt(x) && x.Lt(l.LN_36_UPPER_BOUND) {
		ln36X := l._ln_36(x)
		logXTimesY.Mul(logXTimesY.SDiv(ln36X, l.ONE_18), y)
		tmp.Mul(tmp.SMod(ln36X, l.ONE_18), y)
		logXTimesY.Add(&logXTimesY, tmp.SDiv(&tmp, l.ONE_18))
	} else {
		logXTimesY.Mul(l._ln(x), y)
	}

	logXTimesY.SDiv(&logXTimesY, l.ONE_18)

	if l.MIN_NATURAL_EXPONENT.Sgt(&logXTimesY) || logXTimesY.Sgt(l.MAX_NATURAL_EXPONENT) {
		return nil, ErrProductOutOfBounds
	}

	return l.Exp(&logXTimesY)
}

// https://github.com/balancer/balancer-v2-monorepo/blob/c7d4abbea39834e7778f9ff7999aaceb4e8aa048/pkg/solidity-utils/contracts/math/LogExpMath.sol#L146
func (l *logExpMath) Exp(x *uint256.Int) (*uint256.Int, error) {
	if x.Slt(l.MIN_NATURAL_EXPONENT) || x.Sgt(l.MAX_NATURAL_EXPONENT) {
		return nil, ErrInvalidExponent
	}

	if x.Sign() < 0 {
		var neg uint256.Int
		negativeXExp, err := l.Exp(neg.Neg(x))
		if err != nil {
			return nil, err
		}

		return negativeXExp.Div(neg.Mul(l.ONE_18, l.ONE_18), negativeXExp), nil
	}

	// x is non-negative from here
	rem := *x
	firstAN := big256.U1
	if !rem.Lt(l.x0) {
		rem.Sub(&rem, l.x0)
		firstAN = l.a0
	} else if !rem.Lt(l.x1) {
		rem.Sub(&rem, l.x1)
		firstAN = l.a1
	}

	rem.Mul(&rem, big256.U100)
	product := new(uint256.Int).Set(l.ONE_20)

	for _, t := range [...]struct{ x, a *uint256.Int }{
		{l.x2, l.a2}, {l.x3, l.a3}, {l.x4, l.a4}, {l.x5, l.a5}, {l.x6, l.a6}, {l.x7, l.a7}, {l.x8, l.a8}, {l.x9, l.a9},
	} {
		if !rem.Lt(t.x) {
			rem.Sub(&rem, t.x)
			product.Div(product.Mul(product, t.a), l.ONE_20)
		}
	}

	var seriesSum, term, n uint256.Int
	seriesSum.Add(l.ONE_20, &rem)
	term.Set(&rem)
	for i := uint64(2); i <= 12; i++ {
		term.Div(term.Div(term.Mul(&term, &rem), l.ONE_20), n.SetUint64(i))
		seriesSum.Add(&seriesSum, &term)
	}

	product.Div(product.Mul(product, &seriesSum), l.ONE_20)
	return product.Div(product.Mul(product, firstAN), big256.U100), nil
}

// https://github.com/balancer/balancer-v2-monorepo/blob/c7d4abbea39834e7778f9ff7999aaceb4e8aa048/pkg/solidity-utils/contracts/math/LogExpMath.sol#L466
func (l *logExpMath) _ln_36(x *uint256.Int) *uint256.Int {
	var scaled, z, tmp, zSquared, num, n uint256.Int
	scaled.Mul(x, l.ONE_18)

	z.Mul(z.Sub(&scaled, l.ONE_36), l.ONE_36)
	z.SDiv(&z, tmp.Add(&scaled, l.ONE_36))
	zSquared.SDiv(zSquared.Mul(&z, &z), l.ONE_36)

	num.Set(&z)
	seriesSum := new(uint256.Int).Set(&num)
	for i := uint64(3); i <= 15; i += 2 {
		num.SDiv(num.Mul(&num, &zSquared), l.ONE_36)
		seriesSum.Add(seriesSum, tmp.SDiv(&num, n.SetUint64(i)))
	}

	return seriesSum.Mul(seriesSum, big256.U2)
}

// https://github.com/balancer/balancer-v2-monorepo/blob/c7d4abbea39834e7778f9ff7999aaceb4e8aa048/pkg/solidity-utils/contracts/math/LogExpMath.sol#L326
func (l *logExpMath) _ln(x *uint256.Int) *uint256.Int {
	var a uint256.Int
	a.Set(x)
	if a.Lt(l.ONE_18) {
		var inv uint256.Int
		res := l._ln(inv.Div(inv.Mul(l.ONE_18, l.ONE_18), &a))
		return res.Neg(res)
	}

	var tmp uint256.Int
	sum := new(uint256.Int)
	if !a.Lt(tmp.Mul(l.a0, l.ONE_18)) {
		a.Div(&a, l.a0)
		sum.Add(sum, l.x0)
	}

	if !a.Lt(tmp.Mul(l.a1, l.ONE_18)) {
		a.Div(&a, l.a1)
		sum.Add(sum, l.x1)
	}

	sum.Mul(sum, big256.U100)
	a.Mul(&a, big256.U100)

	for _, t := range [...]struct{ x, a *uint256.Int }{
		{l.x2, l.a2}, {l.x3, l.a3}, {l.x4, l.a4}, {l.x5, l.a5}, {l.x6, l.a6},
		{l.x7, l.a7}, {l.x8, l.a8}, {l.x9, l.a9}, {l.x10, l.a10}, {l.x11, l.a11},
	} {
		if !a.Lt(t.a) {
			a.Div(a.Mul(&a, l.ONE_20), t.a)
			sum.Add(sum, t.x)
		}
	}

	var z, zSquared, num, seriesSum, n uint256.Int
	z.Mul(z.Sub(&a, l.ONE_20), l.ONE_20)
	z.SDiv(&z, tmp.Add(&a, l.ONE_20))
	zSquared.SDiv(zSquared.Mul(&z, &z), l.ONE_20)

	num.Set(&z)
	seriesSum.Set(&z)
	for i := uint64(3); i <= 11; i += 2 {
		num.SDiv(num.Mul(&num, &zSquared), l.ONE_20)
		seriesSum.Add(&seriesSum, tmp.SDiv(&num, n.SetUint64(i)))
	}

	seriesSum.Mul(&seriesSum, big256.U2)

	return sum.SDiv(sum.Add(sum, &seriesSum), big256.U100)
}
