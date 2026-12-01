package unipool

import (
	"github.com/holiman/uint256"
)

// Integer helpers of the deployed pair, vault and Aave pool, with their revert conditions: each returns
// errArithmetic where the contract reverts (solady MulDivFailed/FullMulDivFailed, Aave WadRayMath, a
// checked add/sub/cast of Solidity 0.8).

var (
	u128Max = new(uint256.Int).Sub(new(uint256.Int).Lsh(uint256.NewInt(1), 128), uint256.NewInt(1))

	rayU     = uint256.MustFromDecimal("1000000000000000000000000000")
	halfRayU = uint256.MustFromDecimal("500000000000000000000000000")
	bpsSqU   = uint256.NewInt(bpsDivisor * bpsDivisor)
	yearU    = uint256.NewInt(secondsPerYear)
	oneU     = uint256.NewInt(1)

	// UniPoolPairConstants.BPS_TO_RAY and UniPoolPairState.MAX_INTEREST_RATE_RAY (2_000_000 bps in ray)
	bpsToRayU           = uint256.MustFromDecimal("100000000000000000000000")
	maxInterestRateRayU = uint256.MustFromDecimal("200000000000000000000000000000")
)

// mulDiv is solady FixedPointMathLib.mulDiv: floor(x*y/d), reverting if x*y overflows 256 bits or d == 0.
func mulDiv(z, x, y, d *uint256.Int) error {
	if d.IsZero() {
		return errArithmetic
	}
	var p uint256.Int
	if _, overflow := p.MulOverflow(x, y); overflow {
		return errArithmetic
	}
	z.Div(&p, d)
	return nil
}

// mulDivUp is solady FixedPointMathLib.mulDivUp: ceil(x*y/d), reverting if x*y overflows 256 bits or d == 0.
func mulDivUp(z, x, y, d *uint256.Int) error {
	if d.IsZero() {
		return errArithmetic
	}
	var p, r uint256.Int
	if _, overflow := p.MulOverflow(x, y); overflow {
		return errArithmetic
	}
	r.Mod(&p, d)
	z.Div(&p, d)
	if !r.IsZero() {
		z.Add(z, oneU)
	}
	return nil
}

// fullMulDiv is solady FixedPointMathLib.fullMulDiv: floor(x*y/d) with a 512-bit product, reverting if the
// result does not fit 256 bits or d == 0.
func fullMulDiv(z, x, y, d *uint256.Int) error {
	if d.IsZero() {
		return errArithmetic
	}
	if _, overflow := z.MulDivOverflow(x, y, d); overflow {
		return errArithmetic
	}
	return nil
}

// fullMulDivUp is solady FixedPointMathLib.fullMulDivUp: fullMulDiv plus one when mulmod(x, y, d) != 0,
// reverting when that wraps to zero.
func fullMulDivUp(z, x, y, d *uint256.Int) error {
	if d.IsZero() {
		return errArithmetic
	}
	var r uint256.Int
	r.MulMod(x, y, d)
	if _, overflow := z.MulDivOverflow(x, y, d); overflow {
		return errArithmetic
	}
	if !r.IsZero() {
		if z.Add(z, oneU).IsZero() {
			return errArithmetic
		}
	}
	return nil
}

// rayMul is Aave WadRayMath.rayMul, rounded half up: (a*b + RAY/2) / RAY, reverting on overflow.
func rayMul(z, a, b *uint256.Int) error {
	var p uint256.Int
	if _, overflow := p.MulOverflow(a, b); overflow {
		return errArithmetic
	}
	if _, overflow := p.AddOverflow(&p, halfRayU); overflow {
		return errArithmetic
	}
	z.Div(&p, rayU)
	return nil
}

// rayMulFloor is Aave WadRayMath.rayMulFloor: floor(a*b / RAY), reverting if a*b overflows.
func rayMulFloor(z, a, b *uint256.Int) error {
	var p uint256.Int
	if _, overflow := p.MulOverflow(a, b); overflow {
		return errArithmetic
	}
	z.Div(&p, rayU)
	return nil
}

// rayDivFloor is Aave WadRayMath.rayDivFloor: floor(a*RAY / b), reverting if b == 0 or a*RAY overflows.
func rayDivFloor(z, a, b *uint256.Int) error {
	if b.IsZero() {
		return errArithmetic
	}
	var p uint256.Int
	if _, overflow := p.MulOverflow(a, rayU); overflow {
		return errArithmetic
	}
	z.Div(&p, b)
	return nil
}

// rayDivCeil is Aave WadRayMath.rayDivCeil: ceil(a*RAY / b), reverting if b == 0 or a*RAY overflows.
func rayDivCeil(z, a, b *uint256.Int) error {
	if b.IsZero() {
		return errArithmetic
	}
	var p, r uint256.Int
	if _, overflow := p.MulOverflow(a, rayU); overflow {
		return errArithmetic
	}
	r.Mod(&p, b)
	z.Div(&p, b)
	if !r.IsZero() {
		z.Add(z, oneU)
	}
	return nil
}

// addU128 is a checked uint128 addition (Solidity 0.8 `+=` on a uint128).
func addU128(z, x, y *uint256.Int) error {
	z.Add(x, y)
	if z.Gt(u128Max) {
		return errArithmetic
	}
	return nil
}

// subChecked is a checked subtraction (Solidity 0.8 `-=` on an unsigned integer).
func subChecked(z, x, y *uint256.Int) error {
	if x.Lt(y) {
		return errArithmetic
	}
	z.Sub(x, y)
	return nil
}

// checkU128 is solady SafeCastLib.toUint128.
func checkU128(x *uint256.Int) error {
	if x.Gt(u128Max) {
		return errArithmetic
	}
	return nil
}

// --- interest rate model (UniPoolPairState.sol) ---------------------------------------------------------

// interestParams is the InterestParams of one loan side (UniPoolTypes.sol), as getInterestParamsBps returns it.
type interestParams struct {
	OptimalPointBps        uint64
	InterestRateBaseBps    uint64
	InterestRateOptimalBps uint64
	InterestRateAddBps     uint64
}

// calcInterestRate ports UniPoolPairState.calcInterestRate (State.sol:131-167).
func calcInterestRate(z, totalBorrowed, maxBorrowable *uint256.Int, p *interestParams) error {
	if maxBorrowable.IsZero() {
		z.Set(maxInterestRateRayU)
		return nil
	}
	var rate, usage, vOpt, t, num, den uint256.Int
	rate.Mul(uint256.NewInt(p.InterestRateBaseBps), bpsToRayU)
	if err := mulDiv(&usage, totalBorrowed, bpsDivisorU, maxBorrowable); err != nil {
		return err
	}
	vOpt.Mul(uint256.NewInt(p.InterestRateOptimalBps), bpsToRayU)
	optimalPoint := uint256.NewInt(p.OptimalPointBps)
	if usage.Gt(optimalPoint) {
		rate.Add(&rate, &vOpt)
		// totalBorrowed*BPS > maxBorrowable*optimalPoint here, since usage > optimalPoint; both products fit
		// 256 bits (totalBorrowed is a uint128, maxBorrowable at most a uint128 times a uint16 / BPS)
		num.Mul(bpsDivisorU, totalBorrowed)
		t.Mul(maxBorrowable, optimalPoint)
		if err := subChecked(&num, &num, &t); err != nil {
			return err
		}
		den.Sub(bpsDivisorU, optimalPoint)
		den.Mul(maxBorrowable, &den)
		t.Mul(uint256.NewInt(p.InterestRateAddBps), bpsToRayU)
		if err := mulDiv(&t, &t, &num, &den); err != nil {
			return err
		}
		rate.Add(&rate, &t)
	} else {
		num.Mul(&vOpt, bpsDivisorU)
		den.Mul(optimalPoint, maxBorrowable)
		if err := mulDiv(&t, totalBorrowed, &num, &den); err != nil {
			return err
		}
		rate.Add(&rate, &t)
	}
	if rate.Gt(maxInterestRateRayU) {
		rate.Set(maxInterestRateRayU)
	}
	z.Set(&rate)
	return nil
}

// calcInterestMultiplier ports UniPoolPairState.calcInterestMultiplier (State.sol:220-239): the multiplier is
// reset to RAY when nothing is borrowed, and otherwise grows by the interest rate scaled to the elapsed time.
func calcInterestMultiplier(z *uint256.Int, elapsed uint64, borrowLimitBps uint64, totalBorrowed, reserve,
	multiplier *uint256.Int, p *interestParams) error {
	if totalBorrowed.IsZero() {
		z.Set(rayU)
		return nil
	}
	if elapsed == 0 {
		z.Set(multiplier)
		return nil
	}
	var maxBorrowable, rate, factor uint256.Int
	// rounded up so that the interest rate is rounded down
	if err := fullMulDivUp(&maxBorrowable, reserve, uint256.NewInt(borrowLimitBps), bpsDivisorU); err != nil {
		return err
	}
	if err := calcInterestRate(&rate, totalBorrowed, &maxBorrowable, p); err != nil {
		return err
	}
	if err := mulDiv(&rate, &rate, uint256.NewInt(elapsed), yearU); err != nil {
		return err
	}
	if _, overflow := factor.AddOverflow(rayU, &rate); overflow {
		return errArithmetic
	}
	return fullMulDiv(z, multiplier, &factor, rayU)
}

// --- TickMath (TickMath.sol) and solady FixedPointMathLib.lnWad/expWad ----------------------------------

const (
	minTick = -5785
	maxTick = 11_515
)

var (
	minPriceU = uint256.NewInt(100)
	maxPriceU = uint256.MustFromDecimal(
		"57626083890312999892340166001057398859488393749334177465845960280036004334922")
	lnBaseU     = uint256.NewInt(9_950_330_853_168_083)
	lnWadToRayU = uint256.MustFromDecimal("20723265836946411156")
)

// int256 values below are two's complement uint256: Add/Sub/Mul/Lsh wrap like the EVM, SRsh is `sar` and
// SDiv is `sdiv` (Solidity `/` on int256 truncates toward zero as well).
var (
	lnA1 = uint256.MustFromDecimal("3273285459638523848632254066296")
	lnA2 = uint256.MustFromDecimal("24828157081833163892658089445524")
	lnA3 = uint256.MustFromDecimal("43456485725739037958740375743393")
	lnP0 = uint256.MustFromDecimal("11111509109440967052023855526967")
	lnP1 = uint256.MustFromDecimal("45023709667254063763336534515857")
	lnP2 = uint256.MustFromDecimal("14706773417378608786704636184526")
	lnP3 = new(uint256.Int).Lsh(uint256.MustFromDecimal("795164235651350426258249787498"), 96)
	lnQ0 = uint256.MustFromDecimal("5573035233440673466300451813936")
	lnQ  = [...]*uint256.Int{
		uint256.MustFromDecimal("71694874799317883764090561454958"),
		uint256.MustFromDecimal("283447036172924575727196451306956"),
		uint256.MustFromDecimal("401686690394027663651624208769553"),
		uint256.MustFromDecimal("204048457590392012362485061816622"),
		uint256.MustFromDecimal("31853899698501571402653359427138"),
		uint256.MustFromDecimal("909429971244387300277376558375"),
	}
	lnS = uint256.MustFromDecimal("1677202110996718588342820967067443963516166")
	lnK = uint256.MustFromDecimal("16597577552685614221487285958193947469193820559219878177908093499208371")
	lnC = uint256.MustFromDecimal("600920179829731861736702779321621459595472258049074101567377883020018308")

	expMin   = new(uint256.Int).Neg(uint256.MustFromDecimal("41446531673892822313"))
	expMax   = uint256.MustFromDecimal("135305999368893231589")
	fiveTo18 = uint256.MustFromDecimal("3814697265625")
	expLn2   = uint256.MustFromDecimal("54916777467707473351141471128")
	twoTo95  = new(uint256.Int).Lsh(uint256.NewInt(1), 95)
	expC1    = uint256.MustFromDecimal("1346386616545796478920950773328")
	expC2    = uint256.MustFromDecimal("57155421227552351082224309758442")
	expC3    = uint256.MustFromDecimal("94201549194550492254356042504812")
	expC4    = uint256.MustFromDecimal("28719021644029726153956944680412240")
	expC5    = new(uint256.Int).Lsh(uint256.MustFromDecimal("4385272521454847904659076985693276"), 96)
	expD1    = uint256.MustFromDecimal("2855989394907223263936484059900")
	expD2    = uint256.MustFromDecimal("50020603652535783019961831881945")
	expD3    = uint256.MustFromDecimal("533845033583426703283633433725380")
	expD4    = uint256.MustFromDecimal("3604857256930695427073651918091429")
	expD5    = uint256.MustFromDecimal("14423608567350463180887372962807573")
	expD6    = uint256.MustFromDecimal("26449188498355588339934803723976023")
	expS     = uint256.MustFromDecimal("3822833074963236453042738258902158003155416615667")
)

// lnWad ports solady 0.1.17 FixedPointMathLib.lnWad (FixedPointMathLib.sol:277-347): z = ln(x / 1e18) * 1e18
// as a two's complement int256, for x > 0 as an int256.
func lnWad(z, x *uint256.Int) error {
	if x.Sign() <= 0 {
		return errArithmetic // LnWadUndefined
	}
	var r, xn, p, q, t uint256.Int
	r.SetUint64(uint64(256 - x.BitLen())) // 255 ^ log2(x)
	xn.Lsh(x, uint(r.Uint64()))
	xn.Rsh(&xn, 159)

	t.Add(lnA1, &xn).Mul(&t, &xn).SRsh(&t, 96)
	t.Add(lnA2, &t).Mul(&t, &xn).SRsh(&t, 96)
	t.Add(lnA3, &t).Mul(&t, &xn).SRsh(&t, 96)
	p.Sub(&t, lnP0)
	p.Mul(&p, &xn).SRsh(&p, 96)
	p.Sub(&p, lnP1)
	p.Mul(&p, &xn).SRsh(&p, 96)
	p.Sub(&p, lnP2)
	p.Mul(&p, &xn)
	p.Sub(&p, lnP3)

	q.Add(lnQ0, &xn)
	for _, c := range lnQ {
		q.Mul(&xn, &q).SRsh(&q, 96)
		q.Add(c, &q)
	}

	p.SDiv(&p, &q)
	p.Mul(lnS, &p)
	t.SetUint64(159)
	t.Sub(&t, &r).Mul(lnK, &t)
	p.Add(&t, &p)
	p.Add(lnC, &p)
	z.SRsh(&p, 174)
	return nil
}

// expWad ports solady 0.1.17 FixedPointMathLib.expWad (FixedPointMathLib.sol:207-272): z = exp(x / 1e18) * 1e18
// for a two's complement int256 x.
func expWad(z, x *uint256.Int) error {
	if !x.Sgt(expMin) {
		z.Clear()
		return nil
	}
	if !x.Slt(expMax) {
		return errArithmetic // ExpOverflow
	}
	var v, k, t, y, p, q uint256.Int
	v.Lsh(x, 78)
	v.SDiv(&v, fiveTo18)

	t.Lsh(&v, 96)
	t.SDiv(&t, expLn2).Add(&t, twoTo95)
	k.SRsh(&t, 96)
	t.Mul(&k, expLn2)
	v.Sub(&v, &t)

	y.Add(&v, expC1)
	y.Mul(&y, &v).SRsh(&y, 96)
	y.Add(&y, expC2)
	p.Add(&y, &v)
	p.Sub(&p, expC3)
	p.Mul(&p, &y).SRsh(&p, 96)
	p.Add(&p, expC4)
	p.Mul(&p, &v)
	p.Add(&p, expC5)

	q.Sub(&v, expD1)
	q.Mul(&q, &v).SRsh(&q, 96)
	q.Add(&q, expD2)
	q.Mul(&q, &v).SRsh(&q, 96)
	q.Sub(&q, expD3)
	q.Mul(&q, &v).SRsh(&q, 96)
	q.Add(&q, expD4)
	q.Mul(&q, &v).SRsh(&q, 96)
	q.Sub(&q, expD5)
	q.Mul(&q, &v).SRsh(&q, 96)
	q.Add(&q, expD6)

	p.SDiv(&p, &q)
	p.Mul(&p, expS)
	// k is in [-61, 195], so the shift 195 - k is in [0, 256]
	z.Rsh(&p, uint(195-int64(k.Uint64())))
	return nil
}

// setInt64 sets z to the two's complement int256 of v.
func setInt64(z *uint256.Int, v int64) *uint256.Int {
	if v >= 0 {
		return z.SetUint64(uint64(v))
	}
	z.SetUint64(uint64(-v))
	return z.Neg(z)
}

// calcPriceAtTick ports TickMath.calcPriceAtTick (TickMath.sol:64-69): expWad(tick * LN_BASE + LN_WAD_TO_RAY).
func calcPriceAtTick(z *uint256.Int, tick int) error {
	if tick > maxTick || tick < minTick {
		return ErrTickMathInvalidTick
	}
	var x uint256.Int
	setInt64(&x, int64(tick))
	x.Mul(&x, lnBaseU).Add(&x, lnWadToRayU)
	return expWad(z, &x)
}

// calcTickAtPriceDown ports TickMath.calcTickAtPrice(price, Rounding.Down) (TickMath.sol:78-136): the largest
// tick whose calcPriceAtTick is at most price.
func calcTickAtPriceDown(price *uint256.Int) (int, error) {
	if price.Lt(minPriceU) || price.Gt(maxPriceU) {
		return 0, ErrTickMathInvalidPrice
	}
	if price.Eq(maxPriceU) {
		return maxTick, nil
	}
	var ln, q uint256.Int
	if err := lnWad(&ln, price); err != nil {
		return 0, err
	}
	ln.Sub(&ln, lnWadToRayU)
	var tick int
	if ln.Sign() >= 0 {
		// ln / LN_BASE truncates toward zero, which is the floor for ln >= 0
		tick = int(q.Div(&ln, lnBaseU).Uint64())
	} else {
		// round the magnitude up, then negate: toward negative infinity
		q.Neg(&ln)
		var r uint256.Int
		r.Mod(&q, lnBaseU)
		q.Div(&q, lnBaseU)
		if !r.IsZero() {
			q.Add(&q, oneU)
		}
		tick = -int(q.Uint64())
		if tick < minTick {
			tick = minTick
		}
	}

	var priceAtTick uint256.Int
	if err := calcPriceAtTick(&priceAtTick, tick); err != nil {
		return 0, err
	}
	if priceAtTick.Gt(price) {
		if tick > minTick {
			tick--
		}
		return tick, nil
	}
	var nextPrice uint256.Int
	if err := calcPriceAtTick(&nextPrice, tick+1); err != nil {
		return 0, err
	}
	if !nextPrice.Gt(price) {
		tick++
	}
	return tick, nil
}
