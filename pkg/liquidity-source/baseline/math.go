package baseline

import (
	"errors"

	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Signed values (deltas, fees, ln/exp intermediates) are two's complement uint256.Int. The mul,
// div and add helpers keep magnitudes below 2^255 and report anything larger through ovf.
var (
	wad       = big256.TenPow(18)
	halfWad   = new(uint256.Int).Rsh(wad, 1)
	maxPowArg = new(uint256.Int).Mul(uint256.NewInt(135), wad)
	// surplus is settled or recorded while bTokens are below 95% of the supply
	surplusThresholdPct = uint256.NewInt(950000000000000000)

	expWadMin = new(uint256.Int).Neg(uint256.MustFromDecimal("41446531673892822313"))
	expWadMax = uint256.MustFromDecimal("135305999368893231589")

	errTradeExceedsLimit = errors.New("trade exceeds limit")
	errPriceMustChange   = errors.New("price must change")
	errInvalidCurveState = errors.New("invalid curve state")
	errSolverFailed      = errors.New("solver failed")
)

// val returns x, or zero for a missing state field. Callers must not write to the result.
func val(x *uint256.Int) *uint256.Int {
	if x == nil {
		return big256.U0
	}
	return x
}

// floor0 copies a signed value, raising a negative one to zero.
func floor0(x *uint256.Int) *uint256.Int {
	if x.Sign() <= 0 {
		return new(uint256.Int)
	}
	return x.Clone()
}

func add(x, y *uint256.Int, ovf *bool) (z uint256.Int) {
	_, carry := z.AddOverflow(x, y)
	*ovf = *ovf || carry || z.Sign() < 0
	return z
}

func mulDiv(x, y, d *uint256.Int, ovf *bool) (z uint256.Int) {
	_, over := z.MulDivOverflow(x, y, d)
	*ovf = *ovf || over || z.Sign() < 0
	return z
}

func mulDivUp(x, y, d *uint256.Int, ovf *bool) (z uint256.Int) {
	z = mulDiv(x, y, d, ovf)
	var rem uint256.Int
	if !rem.MulMod(x, y, d).IsZero() {
		z = add(&z, big256.U1, ovf)
	}
	return z
}

func mulWad(x, y *uint256.Int, ovf *bool) uint256.Int   { return mulDiv(x, y, wad, ovf) }
func mulWadUp(x, y *uint256.Int, ovf *bool) uint256.Int { return mulDivUp(x, y, wad, ovf) }
func divWad(x, y *uint256.Int, ovf *bool) uint256.Int   { return mulDiv(x, wad, y, ovf) }
func divWadUp(x, y *uint256.Int, ovf *bool) uint256.Int { return mulDivUp(x, wad, y, ovf) }

// scale multiplies an unsigned amount by 10^(to-from), rounding a division down or up.
func scale(amount *uint256.Int, from, to uint8, up bool, ovf *bool) (z uint256.Int) {
	switch {
	case from < to:
		_, over := z.MulOverflow(amount, big256.TenPow(to-from))
		*ovf = *ovf || over || z.Sign() < 0
	case from > to:
		var rem uint256.Int
		z.DivMod(amount, big256.TenPow(from-to), &rem)
		if up && !rem.IsZero() {
			z.AddUint64(&z, 1)
		}
	default:
		z.Set(amount)
	}
	return z
}

func normalizeWad(amount *uint256.Int, decimals uint8, ovf *bool) uint256.Int {
	return scale(amount, decimals, 18, false, ovf)
}

func denormalizeWad(amount *uint256.Int, decimals uint8, ovf *bool) uint256.Int {
	return scale(amount, 18, decimals, false, ovf)
}

func denormalizeWadUp(amount *uint256.Int, decimals uint8, ovf *bool) uint256.Int {
	return scale(amount, 18, decimals, true, ovf)
}

func toWadSigned(amount *uint256.Int, decimals uint8, ovf *bool) (z uint256.Int) {
	if amount.Sign() >= 0 {
		return normalizeWad(amount, decimals, ovf)
	}
	z.Neg(amount)
	z = normalizeWad(&z, decimals, ovf)
	z.Neg(&z)
	return z
}

// powWad returns x^y in WAD for x > 0.
func powWad(x, y *uint256.Int) (z uint256.Int, err error) {
	lnX, err := lnWad(x)
	if err != nil {
		return z, err
	}
	var abs uint256.Int
	if _, over := abs.MulOverflow(abs.Abs(&lnX), y); over || abs.Sign() < 0 {
		return z, errTradeExceedsLimit
	}
	exponent := abs
	if lnX.Sign() < 0 {
		exponent.Neg(&exponent)
	}
	exponent.SDiv(&exponent, wad)
	if z, err = expWad(&exponent); err != nil {
		return z, err
	}
	if z.IsZero() {
		return z, errTradeExceedsLimit
	}
	return z, nil
}

// mulShift sets z = (z*x >> 96) + c on two's complement values (Solady's polynomial step).
func mulShift(z, x, c *uint256.Int) {
	z.Mul(z, x)
	z.SRsh(z, 96)
	z.Add(z, c)
}

var (
	lnP0 = uint256.MustFromDecimal("3273285459638523848632254066296")
	lnP1 = uint256.MustFromDecimal("24828157081833163892658089445524")
	lnP2 = uint256.MustFromDecimal("43456485725739037958740375743393")
	lnP3 = new(uint256.Int).Neg(uint256.MustFromDecimal("11111509109440967052023855526967"))
	lnP4 = new(uint256.Int).Neg(uint256.MustFromDecimal("45023709667254063763336534515857"))
	lnP5 = new(uint256.Int).Neg(uint256.MustFromDecimal("14706773417378608786704636184526"))
	lnP6 = new(uint256.Int).Lsh(uint256.MustFromDecimal("795164235651350426258249787498"), 96)
	lnQ  = [...]*uint256.Int{
		uint256.MustFromDecimal("71694874799317883764090561454958"),
		uint256.MustFromDecimal("283447036172924575727196451306956"),
		uint256.MustFromDecimal("401686690394027663651624208769553"),
		uint256.MustFromDecimal("204048457590392012362485061816622"),
		uint256.MustFromDecimal("31853899698501571402653359427138"),
		uint256.MustFromDecimal("909429971244387300277376558375"),
	}
	lnQ0     = uint256.MustFromDecimal("5573035233440673466300451813936")
	lnScale  = uint256.MustFromDecimal("1677202110996718588342820967067443963516166")
	lnLn2    = uint256.MustFromDecimal("16597577552685614221487285958193947469193820559219878177908093499208371")
	lnOffset = uint256.MustFromDecimal("600920179829731861736702779321621459595472258049074101567377883020018308")
)

// lnWad is Solady's lnWad; the result is signed.
func lnWad(x *uint256.Int) (p uint256.Int, err error) {
	if x.IsZero() {
		return p, errInvalidCurveState
	}

	r := 256 - x.BitLen()
	var x96, q, tmp uint256.Int
	x96.Lsh(x, uint(r))
	x96.Rsh(&x96, 159)

	p.Add(lnP0, &x96)
	mulShift(&p, &x96, lnP1)
	mulShift(&p, &x96, lnP2)
	mulShift(&p, &x96, lnP3)
	mulShift(&p, &x96, lnP4)
	mulShift(&p, &x96, lnP5)
	p.Mul(&p, &x96)
	p.Sub(&p, lnP6) // two's complement

	q.Add(lnQ0, &x96)
	for _, c := range lnQ {
		mulShift(&q, &x96, c)
	}

	p.SDiv(&p, &q)
	p.Mul(&p, lnScale)
	if r <= 159 {
		tmp.SetUint64(uint64(159 - r))
	} else {
		tmp.Neg(tmp.SetUint64(uint64(r - 159)))
	}
	p.Add(&p, tmp.Mul(&tmp, lnLn2))
	p.Add(&p, lnOffset)
	p.SRsh(&p, 174)
	return p, nil
}

func checkPowLimit(ratio, convexityExp *uint256.Int) error {
	if ratio.Eq(wad) {
		return nil
	}
	lnRatio, err := lnWad(ratio)
	if err != nil {
		return err
	}
	if lnRatio.Sign() < 0 {
		return nil
	}
	var ovf bool
	if arg := mulWad(convexityExp, &lnRatio, &ovf); ovf || arg.Gt(maxPowArg) {
		return errTradeExceedsLimit
	}
	return nil
}

var (
	expDiv = uint256.MustFromDecimal("3814697265625")
	expLn2 = uint256.MustFromDecimal("54916777467707473351141471128")
	expY0  = uint256.MustFromDecimal("1346386616545796478920950773328")
	expY1  = uint256.MustFromDecimal("57155421227552351082224309758442")
	expP0  = uint256.MustFromDecimal("94201549194550492254356042504812")
	expP1  = uint256.MustFromDecimal("28719021644029726153956944680412240")
	expP2  = new(uint256.Int).Lsh(uint256.MustFromDecimal("4385272521454847904659076985693276"), 96)
	expQ0  = uint256.MustFromDecimal("2855989394907223263936484059900")
	expQ   = [...]*uint256.Int{
		uint256.MustFromDecimal("50020603652535783019961831881945"),
		new(uint256.Int).Neg(uint256.MustFromDecimal("533845033583426703283633433725380")),
		uint256.MustFromDecimal("3604857256930695427073651918091429"),
		new(uint256.Int).Neg(uint256.MustFromDecimal("14423608567350463180887372962807573")),
		uint256.MustFromDecimal("26449188498355588339934803723976023"),
	}
	expScale = uint256.MustFromDecimal("3822833074963236453042738258902158003155416615667")
)

// expWad is Solady's expWad on a signed input.
func expWad(x *uint256.Int) (r uint256.Int, err error) {
	if !x.Sgt(expWadMin) {
		return r, nil
	}
	if !x.Slt(expWadMax) {
		return r, errTradeExceedsLimit
	}

	var x2, k, y, p, q, tmp uint256.Int
	x2.SDiv(x2.Lsh(x, 78), expDiv)
	k.SDiv(k.Lsh(&x2, 96), expLn2)
	k.Add(&k, tmp.Lsh(big256.U1, 95))
	k.SRsh(&k, 96)
	x2.Sub(&x2, tmp.Mul(&k, expLn2)) // two's complement

	y.Add(&x2, expY0)
	mulShift(&y, &x2, expY1)
	p.Add(&y, &x2)
	p.Sub(&p, expP0) // two's complement
	mulShift(&p, &y, expP1)
	p.Mul(&p, &x2)
	p.Add(&p, expP2)

	q.Sub(&x2, expQ0) // two's complement
	for _, c := range expQ {
		mulShift(&q, &x2, c)
	}

	r.SDiv(&p, &q)
	r.Mul(&r, expScale)
	shift := 195 - int64(k.Uint64()) // k is small and signed
	if shift < 0 {
		return r, errTradeExceedsLimit
	}
	r.Rsh(&r, uint(shift))
	return r, nil
}
