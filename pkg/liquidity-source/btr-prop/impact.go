package btrprop

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// ImpactFloorLib (dex-evm, pool storageVersion 15): the impact floor and follow-on toll on an
// edge leg's executed price, ported and pinned to the contract's vectors. The tracker applies
// the floor's worst case over the quote window (FloorLeg + PairCut) as an extra haircut.

const (
	impactQ   = 1_000_000
	impactSub = 10
	// impactMaxDispersionPbps is PoolConstantsLib.MAX_DISPERSION_PBPS.
	impactMaxDispersionPbps = 900_000
	// c3 bit positions (LayoutV14Lib.C3_IMP_*).
	c3ImpD  = 88
	c3ImpTD = 109
	c3ImpU  = 141
	c3ImpAL = 173
	c3ImpP  = 176
	// params() field shifts inside the u80 (ImpactFloorLib.P_*).
	pLam = 13
	pCap = 20
	pH   = 24
	pDz  = 28
	pKb  = 45
	pSw  = 53
	pUa  = 56
	pUd  = 72
)

var (
	m16         = uint256.NewInt(0xffff)
	m20         = uint256.NewInt(0xfffff)
	m32         = uint256.NewInt(0xffffffff)
	impactQInt  = uint256.NewInt(impactQ)
	impactScale = uint256.NewInt(1_000_000_000_000)
	// Q^4 = 10^24.
	impactQ4Int = uint256.MustFromDecimal("1000000000000000000000000")
	one         = uint256.NewInt(1)
	mask128     = new(uint256.Int).Sub(new(uint256.Int).Lsh(one, 128), one)
)

func ifSub(a, b uint256.Int) uint256.Int {
	if a.Cmp(&b) > 0 {
		return *new(uint256.Int).Sub(&a, &b)
	}
	return uint256.Int{}
}

func ifMin(a, b uint256.Int) uint256.Int {
	if a.Cmp(&b) < 0 {
		return a
	}
	return b
}

func ifMax(a, b uint256.Int) uint256.Int {
	if a.Cmp(&b) > 0 {
		return a
	}
	return b
}

// ifCeil is ceil(num/den), den > 0.
func ifCeil(num, den *uint256.Int) uint256.Int {
	var q, d uint256.Int
	d.Sub(den, one)
	q.Add(num, &d)
	q.Div(&q, den)
	return q
}

func ifParams(c3 *uint256.Int) uint256.Int {
	var p uint256.Int
	p.Rsh(c3, c3ImpP)
	return p
}

// ifSince is whole seconds since c3's last write, saturating at 0 for a future stamp.
func ifSince(c3 *uint256.Int, now uint64) uint64 {
	var t uint256.Int
	t.Rsh(c3, c3ImpTD)
	td := t.Uint64() & 0xffffffff
	if now > td {
		return now - td
	}
	return 0
}

// ifDecayed is ImpactFloorLib.decayed: |D| at now and its stored sign.
func ifDecayed(c3 *uint256.Int, now uint64) (uint256.Int, bool) {
	var d uint256.Int
	d.Rsh(c3, c3ImpD)
	d.And(&d, m20)
	var sn uint256.Int
	sn.Rsh(c3, c3ImpD+20)
	neg := sn.Uint64()&1 != 0
	p := ifParams(c3)
	var f uint256.Int
	f.Rsh(&p, pH)
	h := f.Uint64() & 0xf
	dt := ifSince(c3, now)
	if h == 0 || dt/h >= 20 {
		return uint256.Int{}, neg
	}
	var m uint256.Int
	m.Rsh(&d, uint(dt/h))
	var sub uint256.Int
	sub.Mul(&m, uint256.NewInt(dt%h))
	sub.Div(&sub, uint256.NewInt(2*h))
	m.Sub(&m, &sub)
	return m, neg
}

// ifSize is ImpactFloorLib.size: u in 2^-SUB ppm, rounded down; Q on an empty book.
func ifSize(vol, s0 *uint256.Int) uint256.Int {
	var r, l, n uint256.Int
	l.And(s0, mask128)
	r.Rsh(s0, 128)
	if r.Cmp(&l) > 0 {
		n.Set(&r)
	} else {
		n.Set(&l)
	}
	if vol.Cmp(&n) >= 0 {
		var q uint256.Int
		q.SetUint64(impactQ << impactSub)
		return q
	}
	var t uint256.Int
	t.Mul(vol, impactQInt)
	t.Lsh(&t, impactSub)
	t.Div(&t, &n)
	return t
}

func ifArmAge(c3 *uint256.Int, now uint64) uint64 {
	var a uint256.Int
	a.Rsh(c3, c3ImpAL)
	al := a.Uint64() & 7
	if al == 0 {
		return 255
	}
	return al - 1 + ifSince(c3, now)
}

// ifF is ImpactFloorLib._f: F(max(a - dz, 0)), F(a) = a^4 up to Q, linear past it.
func ifF(a, dz *uint256.Int) uint256.Int {
	t := ifSub(*a, *dz)
	if t.IsZero() {
		return uint256.Int{}
	}
	if t.Cmp(impactQInt) <= 0 {
		var t2, t4 uint256.Int
		t2.Mul(&t, &t)
		t4.Mul(&t2, &t2)
		return t4
	}
	var d, q4 uint256.Int
	d.Sub(&t, impactQInt)
	d.Mul(&d, uint256.NewInt(4_000_000_000_000_000_000))
	q4.Set(impactQ4Int)
	d.Add(&d, &q4)
	return d
}

// ifArms is ImpactFloorLib._arms (A-2107 / A-2202 / A-2234).
func ifArms(p, x, v *uint256.Int, grow bool) bool {
	vv := *v
	if grow && x.Cmp(&vv) > 0 {
		var m16v uint256.Int
		m16v.Mul(&vv, uint256.NewInt(16))
		if m16v.Cmp(x) >= 0 {
			vv.Set(x)
		}
	}
	var ua uint256.Int
	ua.Rsh(p, pUa)
	ua.And(&ua, m16)
	if vv.Cmp(&ua) < 0 {
		return false
	}
	var ud uint256.Int
	ud.Rsh(p, pUd)
	ud.Mul(&ud, uint256.NewInt(1000))
	var kb uint256.Int
	kb.Rsh(p, pKb)
	kb.And(&kb, uint256.NewInt(0xff))
	var v20, uaKB uint256.Int
	v20.Mul(&vv, uint256.NewInt(20))
	uaKB.Mul(&ua, &kb)
	if ud.IsZero() {
		return v20.Cmp(&uaKB) >= 0
	}
	var three uint256.Int
	three.Mul(&ud, uint256.NewInt(3))
	xm := ifMin(*x, three)
	var lhs, rhs, sum uint256.Int
	lhs.Mul(&v20, &ud)
	sum.Add(&ud, &xm)
	rhs.Mul(&uaKB, &sum)
	return lhs.Cmp(&rhs) >= 0
}

// ifFold is ImpactFloorLib._fold.
func ifFold(p, ca *uint256.Int, dt uint64) uint256.Int {
	var swv, ud uint256.Int
	swv.Rsh(p, pSw)
	sw := (swv.Uint64() & 7) + 1
	ud.Rsh(p, pUd)
	ud.Mul(&ud, uint256.NewInt(1000))
	caAge := ca.Uint64() & 0xff
	var caD uint256.Int
	caD.Rsh(ca, 8)
	var three uint256.Int
	three.Mul(&ud, uint256.NewInt(3))
	caD = ifMin(caD, three)
	var num uint256.Int
	num.Add(&ud, &caD)
	num.Mul(&num, uint256.NewInt(sw-caAge))
	res := ifCeil(&num, uint256.NewInt(sw-dt))
	return ifSub(res, ud)
}

// ifToll is ImpactFloorLib._toll.
func ifToll(ms, p, m, u *uint256.Int, dt uint64, ca, top *uint256.Int) uint256.Int {
	var swv uint256.Int
	swv.Rsh(p, pSw)
	sw := (swv.Uint64() & 7)
	var lo uint256.Int
	caAge := ca.Uint64() & 0xff
	if caAge <= sw && caAge != dt {
		if caAge < dt {
			dt = caAge
		}
		lo = ifFold(p, ca, dt)
	}
	if dt > sw {
		return uint256.Int{}
	}
	var k, den, ud uint256.Int
	k.Rsh(p, pKb)
	k.And(&k, uint256.NewInt(0xff))
	den.SetUint64(20_000_000)
	k.Mul(&k, uint256.NewInt(sw+1-dt))
	den.Mul(&den, uint256.NewInt(sw+1))
	ud.Rsh(p, pUd)
	ud.Mul(&ud, uint256.NewInt(1000))
	if !ud.IsZero() {
		var three, t, y uint256.Int
		three.Mul(&ud, uint256.NewInt(3))
		t = ifMax(*top, lo)
		t = ifMin(t, three)
		y = ifMax(*m, lo)
		y = ifMin(y, t)
		if !u.IsZero() {
			y0 := ifSub(*m, *u)
			y0 = ifMax(y0, lo)
			y0 = ifMin(y0, t)
			var t1, t2, t3, t4, twoU uint256.Int
			t1.Mul(m, &y)
			t1.Lsh(&t1, 1)
			twoU.Lsh(u, 1)
			t2.Add(&y0, &twoU)
			t2.Mul(&y0, &t2)
			t3.Mul(&y, &y)
			t4.Mul(m, &y0)
			t4.Lsh(&t4, 1)
			y.Add(&t1, &t2)
			y.Sub(&y, &t3)
			y.Sub(&y, &t4)
			ud.Mul(&ud, &twoU)
		}
		var sum uint256.Int
		sum.Add(&ud, &y)
		k.Mul(&k, &sum)
		den.Mul(&den, &ud)
	}
	var msK uint256.Int
	msK.Mul(ms, &k)
	return ifCeil(&msK, &den)
}

// impactStep is ImpactFloorLib.step: the floor + follow-on toll on price px (after the v14
// clamp) and the C3 word after it.
func impactStep(px, mark, vol, s0, c3, obs, s *uint256.Int, selling bool, cf *uint256.Int, now uint64, ca *uint256.Int) (uint256.Int, uint256.Int) {
	p := ifParams(c3)
	var aMask uint256.Int
	aMask.And(&p, uint256.NewInt(0x1fff))
	if aMask.IsZero() || vol.IsZero() {
		return *px, *c3
	}
	m, neg := ifDecayed(c3, now)
	grow := m.IsZero() || neg == selling
	var u1 uint256.Int
	if ifSince(c3, now) == 0 {
		u1.Rsh(c3, c3ImpU)
		u1.And(&u1, m32)
	}
	var uPre, uNow uint256.Int
	uPre.Rsh(&u1, impactSub)
	size := ifSize(vol, s0)
	u1.Add(&u1, &size)
	uNow.Rsh(&u1, impactSub)
	var u uint256.Int
	u.Sub(&uNow, &uPre)
	var xv uint256.Int
	if grow {
		xv.Add(&m, &u)
	} else {
		hi := ifMax(m, u)
		lo := ifMin(m, u)
		xv.Sub(&hi, &lo)
	}
	var adj, outPx uint256.Int
	outPx = *px
	if grow || u.Cmp(&m) >= 0 {
		neg = selling
		var dz uint256.Int
		dz.Rsh(&p, pDz)
		dz.And(&dz, new(uint256.Int).SetUint64(0x1ffff))
		c := ifF(&xv, &dz)
		if grow {
			fm := ifF(&m, &dz)
			c.Sub(&c, &fm)
		}
		if !c.IsZero() {
			var lam, capv, age, g10, ag, num, den uint256.Int
			lam.Rsh(&p, pLam)
			lam.And(&lam, uint256.NewInt(0x7f))
			capv.Rsh(&p, pCap)
			capv.And(&capv, uint256.NewInt(0xf))
			age.SetUint64(ifSubU64(now, obs.Uint64()))
			if age.Cmp(&capv) > 0 {
				age.Set(&capv)
			}
			g10.Mul(&lam, &age)
			g10.Add(&g10, uint256.NewInt(10))
			ag.Mul(&aMask, &g10)
			num.Mul(&ag, &c)
			num.Mul(&num, mark)
			den.Set(impactQ4Int)
			den.Mul(&den, &u)
			adj = ifCeil(&num, &den)
		}
		xv = ifMin(xv, *impactQInt)
	}
	al := uint64(0)
	var kb uint256.Int
	kb.Rsh(&p, pKb)
	kb.And(&kb, uint256.NewInt(0xff))
	if !kb.IsZero() {
		var swv uint256.Int
		swv.Rsh(&p, pSw)
		sw := swv.Uint64() & 7
		a := ifArmAge(c3, now)
		if a <= sw {
			al = a + 1
		}
		if !s.IsZero() {
			top := m
			if cf != nil && !cf.IsZero() {
				a = ifArmAge(cf, now)
				var side bool
				top, side = ifDecayed(cf, now)
				if side != (grow == selling) {
					top.Clear()
				}
			}
			var ms, uArg, toll uint256.Int
			ms.Mul(mark, s)
			if !grow {
				uArg.Set(&u)
			}
			toll = ifToll(&ms, &p, &m, &uArg, a, ca, &top)
			adj.Add(&adj, &toll)
		}
		v := new(uint256.Int).Rsh(&u1, impactSub)
		if ifArms(&p, &xv, v, grow) {
			al = 1
		}
	}
	if !adj.IsZero() {
		var capMul, capAdj uint256.Int
		capMul.Mul(mark, uint256.NewInt(impactMaxDispersionPbps))
		capAdj.Div(&capMul, impactQInt)
		if adj.Cmp(&capAdj) > 0 {
			adj.Set(&capAdj)
		}
		if selling {
			if outPx.Cmp(&adj) > 0 {
				outPx.Sub(&outPx, &adj)
			} else {
				outPx.SetUint64(1)
			}
		} else {
			outPx.Add(&outPx, &adj)
		}
	}
	if u1.Cmp(m32) > 0 {
		var mask, hi uint256.Int
		mask.SetUint64((1 << impactSub) - 1)
		hi.Set(m32)
		hi.Xor(&hi, &mask)
		u1.Set(&hi)
	}
	if neg {
		var one20 uint256.Int
		one20.Lsh(one, 20)
		xv.Or(&xv, &one20)
	}
	var stateMask, keep, out, t uint256.Int
	stateMask.Sub(new(uint256.Int).Lsh(one, c3ImpD), one)
	stateMask.Lsh(&stateMask, c3ImpD)
	keep.Not(&stateMask)
	out.And(c3, &keep)
	t.Lsh(&xv, c3ImpD)
	out.Or(&out, &t)
	t.SetUint64(now & 0xffffffff)
	t.Lsh(&t, c3ImpTD)
	out.Or(&out, &t)
	t.Lsh(&u1, c3ImpU)
	out.Or(&out, &t)
	t.SetUint64(al)
	t.Lsh(&t, c3ImpAL)
	out.Or(&out, &t)
	return outPx, out
}

func ifSubU64(a, b uint64) uint64 {
	if a > b {
		return a - b
	}
	return 0
}

// floorAdjRatio bounds a leg's price adjustment (as a fraction of mark) over the quote window,
// returned as num/den and capped at MAX_DISPERSION_PBPS.
//   - Floor: c <= F(m + u) - F(m) (the carried |D| only decays), g10 <= g10 at tExec. A nil or
//     zero vol is an unknown size and takes u = Q.
//   - used is what this route already moved through the leg. It adds to m, and it has armed the
//     follow-on toll: spread*Kb/20, times 1 + min(m, 3*ud)/ud (ImpactFloorLib._toll at dt = 0).
//
// A toll armed by someone else's swap or a keeper push after the sample is not priced.
func floorAdjRatio(fl *FloorLeg, vol, used *uint256.Int, spread, tExec uint64) (num, den uint256.Int) {
	den.SetUint64(1)
	if fl == nil || fl.A == 0 {
		return num, den
	}
	u, m := bookPpm(vol, fl.Book), uint256.Int{}
	if vol == nil || vol.IsZero() {
		u.SetUint64(impactQ)
	}
	routed := used != nil && !used.IsZero()
	if routed {
		m = bookPpm(used, fl.Book)
	}
	m.AddUint64(&m, uint64(fl.M0))
	if m.Gt(impactQInt) {
		m.Set(impactQInt)
	}
	var x, dz uint256.Int
	x.Add(&m, &u)
	dz.SetUint64(uint64(fl.Dz))
	c, fm := ifF(&x, &dz), ifF(&m, &dz)
	if c.Sub(&c, &fm); !c.IsZero() {
		g10 := 10 + uint64(fl.Lam)*min(ifSubU64(tExec, fl.FloorAt), uint64(fl.Cap))
		num.Mul(&c, uint256.NewInt(uint64(fl.A)*g10))
		den.Mul(&u, impactQ4Int)
	}
	if routed && fl.Kb != 0 {
		var tn, td uint256.Int
		tn.SetUint64(spread * uint64(fl.Kb))
		td.SetUint64(20_000_000)
		if ud := uint64(fl.Ud) * 1000; ud != 0 {
			tn.Mul(&tn, uint256.NewInt(ud+min(m.Uint64(), 3*ud)))
			td.Mul(&td, uint256.NewInt(ud))
		}
		// Sum in 1e12 fixed point: a common denominator would overflow floorFactor's products.
		var toll uint256.Int
		big256.MulDivUp(&num, &num, impactScale, &den)
		big256.MulDivUp(&toll, &tn, impactScale, &td)
		num.Add(&num, &toll)
		den.Set(impactScale)
	}
	var lhs, rhs uint256.Int
	lhs.Mul(&num, impactQInt)
	rhs.Mul(&den, uint256.NewInt(impactMaxDispersionPbps))
	if lhs.Gt(&rhs) {
		num.SetUint64(impactMaxDispersionPbps)
		den.Set(impactQInt)
	}
	return num, den
}

// bookPpm is vol over the leg's book in ppm, capped at Q. An unknown or empty book reads Q.
func bookPpm(vol, book *uint256.Int) (u uint256.Int) {
	if vol == nil || book == nil || book.IsZero() {
		return *u.Set(impactQInt)
	}
	u.Mul(vol, impactQInt)
	u.Div(&u, book)
	if u.Gt(impactQInt) {
		u.Set(impactQInt)
	}
	return u
}
