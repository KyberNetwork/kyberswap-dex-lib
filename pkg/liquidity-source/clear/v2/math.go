package clearv2

import (
	"github.com/holiman/uint256"
)

// Ports of ClearBaseReserve / ClearMetaReserve rebalanceSwap, previewRebalance and
// maxRebalanceAmountIn (Sourcify-verified, impl 0xfd47c211... and 0xbe499253...). Every
// amount and state value is below 2^maxBits, and every scale below 2^60 and price below 2^67,
// so the Mul chains below stay under 2^256: Mul then Div on stack temps, floors in
// the contract's order.

var (
	uBPS = uint256.NewInt(bps)
	uWad = uint256.NewInt(1e18)
)

// engine is the part of a reserve the simulator needs. Token indexes follow the pool tokens.
type engine interface {
	// open mirrors whenNotPaused, over-weight(out) and priceable(in, out).
	open(in, out int) bool
	quote(in, out int, amtIn, res *uint256.Int) error
	// overshoots mirrors _rebalanceOvershoots.
	overshoots(in, out int, amtIn, amtOut *uint256.Int) (bool, error)
	// maxIn mirrors _maxRebalanceAmountIn (callers gate on open).
	maxIn(in, out int, res *uint256.Int) error
	expiry() int64
	// held is the accounted balance and IOU supply of token i.
	held(i int) (acc, iou *uint256.Int)
}

// ceilDepegBps is tokenIn's discount to its own redemption price in bps, rounded up.
func ceilDepegBps(price, red *uint256.Int) (d uint256.Int) {
	if !price.Lt(red) {
		return
	}
	d.Sub(red, price)
	d.Mul(&d, uBPS)
	d.Add(&d, red)
	d.SubUint64(&d, 1)
	return *d.Div(&d, red)
}

func gtBps(d *uint256.Int, limit uint64) bool {
	return d.Gt(uint256.NewInt(limit))
}

// ---- base reserve ----

type baseReserve struct {
	paused                            bool
	exp                               int64
	swapMin, trigger                  uint64
	scale, accounted, iou, price, red []uint256.Int
	supply                            uint256.Int
}

func (b *baseReserve) expiry() int64 { return b.exp }

func (b *baseReserve) netValue(i int) (v uint256.Int) {
	if b.accounted[i].Gt(&b.iou[i]) {
		v.Sub(&b.accounted[i], &b.iou[i])
		v.Mul(&v, &b.scale[i])
	}
	return
}

// nav is totalReserveValue: gross accounted value less IOU debt, floored at 0.
func (b *baseReserve) nav() (nav uint256.Int) {
	var gross, debt, t uint256.Int
	for i := range b.scale {
		gross.Add(&gross, t.Mul(&b.accounted[i], &b.scale[i]))
		debt.Add(&debt, t.Mul(&b.iou[i], &b.scale[i]))
	}
	if gross.Gt(&debt) {
		nav.Sub(&gross, &debt)
	}
	return
}

// avgPriceAndRedemption is averagePriceAndRedemptionPrice: net-value weighted, (0, 0) if empty.
func (b *baseReserve) avgPriceAndRedemption() (price, red uint256.Int) {
	var total, pAcc, rAcc, par, t uint256.Int
	for i := range b.scale {
		par = b.netValue(i)
		total.Add(&total, &par)
		pAcc.Add(&pAcc, t.Mul(&b.price[i], &par))
		rAcc.Add(&rAcc, t.Mul(&b.red[i], &par))
	}
	if total.IsZero() {
		return
	}
	price.Div(&pAcc, &total)
	red.Div(&rAcc, &total)
	return
}

// convertToValue is the bLP share to par value conversion, with the virtual offset of 1.
func (b *baseReserve) convertToValue(shares *uint256.Int) (v uint256.Int) {
	nav := b.nav()
	nav.AddUint64(&nav, 1)
	v.AddUint64(&b.supply, 1)
	var t uint256.Int
	t.Mul(shares, &nav)
	return *v.Div(&t, &v)
}

func (b *baseReserve) convertToShares(value *uint256.Int) (s uint256.Int, err error) {
	nav := b.nav()
	if !b.supply.IsZero() && nav.IsZero() {
		return s, ErrInsolvent
	}
	nav.AddUint64(&nav, 1)
	s.AddUint64(&b.supply, 1)
	s.Mul(value, &s)
	return *s.Div(&s, &nav), nil
}

func (b *baseReserve) overWeight(out int) bool {
	nav := b.nav()
	if nav.IsZero() {
		return false
	}
	v, t := b.netValue(out), uint256.Int{}
	v.Mul(&v, uBPS)
	t.SetUint64(b.trigger)
	t.Mul(&t, &nav)
	return !v.Lt(&t)
}

func (b *baseReserve) open(in, out int) bool {
	if b.paused || !b.overWeight(out) {
		return false
	}
	d := ceilDepegBps(&b.price[in], &b.red[in])
	return !gtBps(&d, b.swapMin)
}

func (b *baseReserve) quote(in, out int, amtIn, res *uint256.Int) error {
	var den uint256.Int
	den.Mul(&b.red[out], &b.scale[out])
	if den.IsZero() {
		return ErrZeroPrice
	}
	res.Mul(amtIn, &b.scale[in])
	res.Mul(res, &b.red[in])
	res.Div(res, uWad)
	res.Mul(res, uWad)
	res.Div(res, &den)
	return nil
}

func (b *baseReserve) target() *uint256.Int {
	return uint256.NewInt(bps / uint64(len(b.scale)))
}

func (b *baseReserve) overshoots(in, out int, amtIn, amtOut *uint256.Int) (bool, error) {
	var valueIn, valueOut, navAfter uint256.Int
	valueIn.Mul(amtIn, &b.scale[in])
	valueOut.Mul(amtOut, &b.scale[out])
	navAfter = b.nav()
	navAfter.Add(&navAfter, &valueIn)
	if !navAfter.Gt(&valueOut) {
		return true, nil
	}
	navAfter.Sub(&navAfter, &valueOut)
	inAfter := b.netValue(in)
	inAfter.Add(&inAfter, &valueIn)
	inAfter.Mul(&inAfter, uBPS)
	navAfter.Mul(&navAfter, b.target())
	return inAfter.Gt(&navAfter), nil
}

func (b *baseReserve) maxIn(in, out int, res *uint256.Int) error {
	res.Clear()
	tgt, tvl, inValue := b.target(), b.nav(), b.netValue(in)
	var t, num, den uint256.Int
	t.Mul(&inValue, uBPS)
	num.Mul(tgt, &tvl)
	if !t.Lt(&num) { // already at or above its share
		return nil
	}
	if b.red[out].IsZero() {
		return ErrZeroPrice
	}
	num.Sub(&num, &t)
	num.Mul(&num, &b.red[out])
	den.Mul(uBPS, &b.red[out])
	if b.red[out].Lt(&b.red[in]) {
		t.Sub(&b.red[in], &b.red[out])
		den.Add(&den, t.Mul(tgt, &t))
	} else {
		t.Sub(&b.red[out], &b.red[in])
		den.Sub(&den, t.Mul(tgt, &t))
	}
	res.Div(&num, &den)
	res.Div(res, &b.scale[in])
	return nil
}

// ---- meta reserve; token 0 is bLP (the base reserve), token 1 is the native stable ----

type metaReserve struct {
	paused               bool
	exp                  int64
	swapMin, target, dev uint64
	scaleN, priceN, redN uint256.Int
	accounted, iou       [2]uint256.Int
	base                 *baseReserve
}

func (m *metaReserve) expiry() int64 { return min(m.exp, m.base.exp) }

// legValueOf is par value at the redemption price: the base reserve's convertToRedemptionValue
// for bLP, amount * nativeScale * redemption / 1e18 for the native leg.
func (m *metaReserve) legValueOf(leg int, amt *uint256.Int) (v uint256.Int) {
	if leg == 1 {
		v.Mul(amt, &m.scaleN)
		v.Mul(&v, &m.redN)
		return *v.Div(&v, uWad)
	}
	_, avgRed := m.base.avgPriceAndRedemption()
	v = m.base.convertToValue(amt)
	v.Mul(&v, &avgRed)
	return *v.Div(&v, uWad)
}

// legUnitsOf is the floor inverse of legValueOf.
func (m *metaReserve) legUnitsOf(leg int, value *uint256.Int) (u uint256.Int, err error) {
	if value.IsZero() {
		return
	}
	if leg == 1 {
		var den uint256.Int
		den.Mul(&m.redN, &m.scaleN)
		if den.IsZero() {
			return u, ErrZeroPrice
		}
		u.Mul(value, uWad)
		return *u.Div(&u, &den), nil
	}
	_, avgRed := m.base.avgPriceAndRedemption()
	if avgRed.IsZero() {
		return u, ErrInvalidAmount
	}
	u.Mul(value, uWad)
	u.Div(&u, &avgRed)
	return m.base.convertToShares(&u)
}

func (m *metaReserve) netBalance(leg int) (n uint256.Int) {
	if m.accounted[leg].Gt(&m.iou[leg]) {
		n.Sub(&m.accounted[leg], &m.iou[leg])
	}
	return
}

func (m *metaReserve) netLegValue(leg int) uint256.Int {
	n := m.netBalance(leg)
	return m.legValueOf(leg, &n)
}

func (m *metaReserve) nav() (nav uint256.Int) {
	gross := m.legValueOf(0, &m.accounted[0])
	nv := m.legValueOf(1, &m.accounted[1])
	gross.Add(&gross, &nv)
	debt := m.legValueOf(0, &m.iou[0])
	nv = m.legValueOf(1, &m.iou[1])
	debt.Add(&debt, &nv)
	if gross.Gt(&debt) {
		nav.Sub(&gross, &debt)
	}
	return
}

func (m *metaReserve) targetBps(leg int) uint64 {
	if leg == 1 {
		return bps - m.target
	}
	return m.target
}

// discount is _rebalanceDepegBps(tokenIn): market vs redemption of tokenIn only. bLP prices are
// navPerShare * the base reserve's average price / redemption.
func (m *metaReserve) discount(in int) uint256.Int {
	if in == 1 {
		return ceilDepegBps(&m.priceN, &m.redN)
	}
	avgP, avgR := m.base.avgPriceAndRedemption()
	nps := m.base.convertToValue(uWad)
	avgP.Mul(&nps, &avgP)
	avgP.Div(&avgP, uWad)
	avgR.Mul(&nps, &avgR)
	avgR.Div(&avgR, uWad)
	return ceilDepegBps(&avgP, &avgR)
}

func (m *metaReserve) open(in, out int) bool {
	if m.paused {
		return false
	}
	nav := m.nav()
	if nav.IsZero() {
		return false
	}
	lv, t := m.netLegValue(out), uint256.Int{}
	lv.Mul(&lv, uBPS)
	t.SetUint64(m.targetBps(out) + m.dev)
	t.Mul(&t, &nav)
	if !lv.Gt(&t) {
		return false
	}
	d := m.discount(in)
	return !gtBps(&d, m.swapMin)
}

func (m *metaReserve) quote(in, out int, amtIn, res *uint256.Int) error {
	v := m.legValueOf(in, amtIn)
	u, err := m.legUnitsOf(out, &v)
	*res = u
	return err
}

func (m *metaReserve) overshoots(in, out int, amtIn, amtOut *uint256.Int) (bool, error) {
	valueIn := m.legValueOf(in, amtIn)
	valueOut := m.legValueOf(out, amtOut)
	navAfter := m.nav()
	navAfter.Add(&navAfter, &valueIn)
	if !navAfter.Gt(&valueOut) {
		return true, nil
	}
	navAfter.Sub(&navAfter, &valueOut)
	legIn := m.netLegValue(in)
	legIn.Add(&legIn, &valueIn)
	legIn.Mul(&legIn, uBPS)
	navAfter.Mul(&navAfter, uint256.NewInt(m.targetBps(in)))
	return legIn.Gt(&navAfter), nil
}

func (m *metaReserve) maxIn(in, _ int, res *uint256.Int) error {
	res.Clear()
	tgt, nav, inValue := uint256.NewInt(m.targetBps(in)), m.nav(), m.netLegValue(in)
	var t, num uint256.Int
	t.Mul(&inValue, uBPS)
	num.Mul(tgt, &nav)
	if !t.Lt(&num) {
		return nil
	}
	num.Sub(&num, &t)
	num.Div(&num, uBPS)
	u, err := m.legUnitsOf(in, &num)
	*res = u
	return err
}

func (b *baseReserve) held(i int) (acc, iou *uint256.Int) { return &b.accounted[i], &b.iou[i] }
func (m *metaReserve) held(i int) (acc, iou *uint256.Int) { return &m.accounted[i], &m.iou[i] }
