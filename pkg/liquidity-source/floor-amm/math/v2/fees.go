package floorv2

// The five fee legs (Rust: v2::fees): backing, team, platform, $FLOOR, holder, each ⌈amount·ppm ÷ 10⁶⌉ on the book's amount.

const (
	FeeLegs       = 5
	FeeDefaultPpm = 100
	LegBacking    = 0
	LegTeam       = 1
	LegPlatform   = 2
	LegFloor      = 3
	LegHolder     = 4
	ppm           = 1_000_000
)

// DefaultFeePpm is v2::fees::DEFAULT_FEE_PPM.
var DefaultFeePpm = [FeeLegs]uint32{FeeDefaultPpm, FeeDefaultPpm, FeeDefaultPpm, FeeDefaultPpm, FeeDefaultPpm}

// FeeLeg is ⌈amount·ppm ÷ 10⁶⌉ (money u128; ppm ≤ 10⁶ keeps it ≤ amount).
func FeeLeg(amount U, p uint32) U {
	v, err := mulDiv(amount, n(uint64(p)), n(ppm), Up)
	if err != nil || !fits128(v) {
		return amount
	}
	return v
}

// FeeLegsOf is v2::fees::fee_legs.
func FeeLegsOf(amount U, p *[FeeLegs]uint32) [FeeLegs]U {
	var f [FeeLegs]U
	for i := range f {
		f[i] = FeeLeg(amount, p[i])
	}
	return f
}

// FeeTotal is Σ legs, saturating at 2^128 − 1.
func FeeTotal(f *[FeeLegs]U) U {
	var t U
	for _, x := range f {
		t = satAdd128(t, x)
	}
	return t
}

func satAdd128(a, b U) U {
	c := add(a, b)
	if !fits128(c) {
		return sub(pow2(128), n(1))
	}
	return c
}

// GrossForNet is net + Σ legs(net); ok = false past u128.
func GrossForNet(net U, p *[FeeLegs]uint32) (U, bool) {
	f := FeeLegsOf(net, p)
	g, err := addM(net, FeeTotal(&f))
	return g, err == nil
}

// NetFromGross is the largest net with GrossForNet(net) ≤ gross.
func NetFromGross(gross U, p *[FeeLegs]uint32) U {
	var sum uint64
	for _, x := range p {
		sum += uint64(x)
	}
	net, err := mulDiv(gross, n(ppm), n(ppm+sum), Down)
	if err != nil {
		net = zero
	}
	one := n(1)
	for lt(net, gross) {
		g, ok := GrossForNet(add(net, one), p)
		if !ok || gt(g, gross) {
			break
		}
		net = add(net, one)
	}
	for !isZ(net) {
		g, ok := GrossForNet(net, p)
		if ok && le(g, gross) {
			break
		}
		net = sub(net, one)
	}
	return net
}

// log2X64 is fixed::log2_x64: log2(v) for v ≥ 1 as Q64.64,
// rounded down; false for 0.
func log2X64(v U) (U, bool) {
	if isZ(v) {
		return zero, false
	}
	msb := uint(v.BitLen() - 1)
	var m U
	m.Lsh(&v, 127-msb)
	var frac uint64
	for i := 0; i < 64; i++ {
		var p, bit U
		p.Mul(&m, &m)
		bit.Rsh(&p, 255)
		frac = frac<<1 | bit.Uint64()
		if bit.Uint64() == 1 {
			m.Rsh(&p, 128)
		} else {
			m.Rsh(&p, 127)
		}
	}
	var r U
	r.SetUint64(uint64(msb))
	r.Lsh(&r, 64)
	var f U
	f.SetUint64(frac)
	r.Or(&r, &f)
	return r, true
}

// PregradPpm is v2::fees::PREGRAD_PPM (A-12): before graduation Platform 0.40 % + $FLOOR 0.10 %, flat; the other
// legs 0.
var PregradPpm = [FeeLegs]uint32{0, 0, 4_000, 1_000, 0}

// RatesAt is v2::fees::rates_at: PregradPpm while not graduated, unless own (a genesis book keeps its row's curve);
// from graduation on the curve (PpmAt).
func RatesAt(graduated, own bool, end, start *[FeeLegs]uint32, sqrtA, sqrtB, sqrtP U) [FeeLegs]uint32 {
	if !graduated && !own {
		return PregradPpm
	}
	return PpmAt(end, start, sqrtA, sqrtB, sqrtP)
}

// PpmAt is v2::fees::ppm_at: the legs' rates at sqrtP on a fee curve. Each leg is start at or under sqrtA, end at or over
// sqrtB, between them even in log2 of the price: ⌈(start·w + end·(2⁶⁴ − w)) ÷ 2⁶⁴⌉. sqrtB == 0 is no curve.
func PpmAt(end, start *[FeeLegs]uint32, sqrtA, sqrtB, sqrtP U) [FeeLegs]uint32 {
	if isZ(sqrtB) || ge(sqrtP, sqrtB) {
		return *end
	}
	if le(sqrtP, sqrtA) {
		return *start
	}
	lg := func(x U) U { v, _ := log2X64(x); return v }
	la, lb, lp := lg(sqrtA), lg(sqrtB), lg(sqrtP)
	one := pow2(64)
	var w U
	if gt(lb, la) {
		var d U
		if gt(lb, lp) {
			d = sub(lb, lp)
		}
		q, err := mulDiv(d, one, sub(lb, la), Down)
		if err != nil {
			q = zero
		}
		w = umin(q, one)
	}
	var f [FeeLegs]uint32
	for i := range f {
		x := add(mul(n(uint64(start[i])), w), mul(n(uint64(end[i])), sub(one, w)))
		x = add(x, sub(one, n(1)))
		x.Rsh(&x, 64)
		f[i] = uint32(x.Uint64())
	}
	return f
}

// Cheaper is, leg by leg, the lower of two rate sets (a buy's re-fill sizes at the cheaper of where it started and where
// its first walk ended).
func Cheaper(a, b *[FeeLegs]uint32) [FeeLegs]uint32 {
	var c [FeeLegs]uint32
	for i := range c {
		c[i] = min(a[i], b[i])
	}
	return c
}

// FeeAcc is v2::fees::FeeAcc: a trade's fee legs on the curve, step by step. Each walk step's money q is charged at the
// cheaper, leg by leg, of the rates at the TRADE's start (Pre) and where the STEP ends; each leg is ⌈Σ q·rate ÷ 10⁶⌉ once
// (Whole plus a remainder under 10⁶). Without a curve every step is at Pre: bit for bit FeeLeg.
type FeeAcc struct {
	Pre        [FeeLegs]uint32
	Whole, Rem [FeeLegs]U
}

// NewFeeAcc starts a charge at the trade's start rates.
func NewFeeAcc(pre [FeeLegs]uint32) FeeAcc { return FeeAcc{Pre: pre} }

// Add charges one step's money q at min(Pre, at); false past u128.
func (a *FeeAcc) Add(q U, at *[FeeLegs]uint32) bool {
	m := n(ppm)
	var qh, ql U
	qh.Div(&q, &m)
	ql.Mod(&q, &m)
	w, r2 := a.Whole, a.Rem
	for i := 0; i < FeeLegs; i++ {
		r := n(uint64(min(a.Pre[i], at[i])))
		lo := mul(ql, r)
		var lm, ld, rd U
		lm.Mod(&lo, &m)
		ld.Div(&lo, &m)
		rem := add(r2[i], lm)
		rd.Div(&rem, &m)
		x := add(add(add(w[i], mul(qh, r)), ld), rd)
		if !fits128(x) {
			return false
		}
		w[i] = x
		r2[i].Mod(&rem, &m)
	}
	a.Whole, a.Rem = w, r2
	return true
}

// Legs is the legs charged: ⌈Σ q·rate ÷ 10⁶⌉ each (saturating at u128).
func (a *FeeAcc) Legs() [FeeLegs]U {
	var f [FeeLegs]U
	max := sub(pow2(128), n(1))
	for i := range f {
		v := a.Whole[i]
		if !isZ(a.Rem[i]) {
			v = add(v, n(1))
		}
		if gt(v, max) {
			v = max
		}
		f[i] = v
	}
	return f
}
