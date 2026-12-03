package curve

import (
	"github.com/holiman/uint256"

	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// The port of CryptoSwapMath. CryptoSwapMath has no
// `unchecked` block: every + − * / below is checked (fp.Add … fp.Div), in the source's operation order. The only
// assembly, {RootResidual}, wraps as the EVM does.

func u64(v uint64) uint256.Int { return *uint256.NewInt(v) }

func dec(s string) uint256.Int { return *uint256.MustFromDecimal(s) }

// Read-only constants. Never the receiver of a uint256 operation.
var (
	wad          = fp.WAD
	wadSq        = dec("1000000000000000000000000000000000000") // CryptoSwapMath.WAD_SQ, 1e36
	fourWadSq    = dec("4000000000000000000000000000000000000") // 4·WAD_SQ
	twoWad       = dec("2000000000000000000")
	threeWad     = dec("3000000000000000000")
	fourWad      = dec("4000000000000000000")
	eightWad     = dec("8000000000000000000")
	hundredWad   = dec("100000000000000000000")
	wadOver128   = dec("7812500000000000") // WAD / 128
	tenPow14     = u64(100_000_000_000_000)
	tenPow16     = u64(10_000_000_000_000_000)
	hundred      = u64(100)
	zero         = uint256.Int{}
	one          = u64(1)
	two          = u64(2)
	three        = u64(3)
	four         = u64(4)
	sixteen      = u64(16)
	aMul         = u64(10_000) // A_MULTIPLIER
	aMulWad      = dec("10000000000000000000000")
	iwad         = dec("1000000000000000000") // IWAD as an int256 word
	twentySeven  = u64(27)
	millionI     = u64(1_000_000) // the Cardano p floor, 1e6
	twoPow128    = func() uint256.Int { var z uint256.Int; z.Lsh(uint256.NewInt(1), 128); return z }()
	twoPow250    = func() uint256.Int { var z uint256.Int; z.Lsh(uint256.NewInt(1), 250); return z }()
	negTwoPow250 = func() uint256.Int { var z uint256.Int; z.Neg(&twoPow250); return z }()
)

const (
	rootKMax        = 195 // ROOT_K_MAX
	rootWindowShift = 60  // ROOT_WINDOW_SHIFT
	rootWindowWei   = 16  // ROOT_WINDOW_WEI
)

// checkParams is the ann/gamma gate every solver opens with: CryptoSwapInvalidInput outside the domain.
func checkParams(ann, gamma *uint256.Int) {
	if ann.Lt(MinA) || ann.Gt(MaxA) || gamma.Lt(MinGamma) || gamma.Gt(MaxGamma) {
		revert.Throw(revert.ErrCryptoSwapInvalidInput)
	}
}

// sortDesc is `(hi, lo) = x0 >= x1 ? (x0, x1) : (x1, x0)`.
func sortDesc(x0, x1 *uint256.Int) (hi, lo *uint256.Int) {
	if x0.Lt(x1) {
		return x1, x0
	}
	return x0, x1
}

// belowRatio is `lo * WAD / hi < MIN_X_RATIO` (checked; hi is at least MIN_X here).
func belowRatio(hi, lo *uint256.Int) bool {
	t := fp.Mul(lo, wad)
	t = fp.Div(&t, hi)
	return t.Lt(MinXRatio)
}

// absDiff is `a > b ? a - b : b - a`.
func absDiff(a, b *uint256.Int) (z uint256.Int) {
	if a.Gt(b) {
		z.Sub(a, b)
	} else {
		z.Sub(b, a)
	}
	return z
}

// GetD is the invariant D of (x0, x1); CryptoSwapInvalidInput where TryGetD fails as a value.
//
// port of CryptoSwapMath._getD.
func GetD(ann, gamma, x0, x1 *uint256.Int) uint256.Int {
	d, ok := TryGetD(ann, gamma, x0, x1)
	if !ok {
		revert.Throw(revert.ErrCryptoSwapInvalidInput)
	}
	return d
}

// TryGetD is the cold Newton solve of D. Relative geometry fails as (0, false), the [MinD, MaxD] band as
// (d, false); the parameter range, the largest balance's scale and non-convergence revert.
//
// port of CryptoSwapMath._tryGetD.
func TryGetD(ann, gamma, x0, x1 *uint256.Int) (d uint256.Int, ok bool) {
	checkParams(ann, gamma)
	hi, lo := sortDesc(x0, x1)
	if hi.Lt(MinX) || hi.Gt(MaxX) {
		revert.Throw(revert.ErrCryptoSwapInvalidInput)
	}
	if belowRatio(hi, lo) {
		return zero, false
	}
	// d_ = 2 * sqrt(hi * lo)
	p := fp.Mul(hi, lo)
	s := fp.Sqrt(&p)
	d = fp.Mul(&two, &s)
	for range MaxIter {
		dPrev := d
		if d.IsZero() {
			return zero, false
		}
		d = newtonDStep(ann, gamma, hi, lo, &d)
		if converged(&d, &dPrev) {
			return classifyD(gamma, hi, lo, &d)
		}
	}
	// below MIN_D the tolerance floors at 100 wei, which a high-gamma step's rounding can cycle around: classified
	if !d.IsZero() && d.Lt(MinD) {
		return classifyD(gamma, hi, lo, &d)
	}
	revert.Throw(revert.ErrCryptoSwapConvergence)
	return zero, false
}

// converged is the D loop's test `diff * 10**14 < max(10**16, d_)`.
func converged(d, dPrev *uint256.Int) bool {
	diff := absDiff(d, dPrev)
	lhs := fp.Mul(&diff, &tenPow14)
	rhs := fp.Max(&tenPow16, d)
	return lhs.Lt(&rhs)
}

// TryGetDSeeded is TryGetD warm-started at dSeed (0: cold), the seed clamped into [2·√(x0·x1), x0 + x1]; a warm
// attempt that misses within SeededMaxIter or settles outside the domain re-solves cold.
//
// port of CryptoSwapMath._tryGetDSeeded.
func TryGetDSeeded(ann, gamma, x0, x1, dSeed *uint256.Int) (d uint256.Int, ok bool) {
	if !dSeed.IsZero() {
		checkParams(ann, gamma)
		hi, lo := sortDesc(x0, x1)
		if hi.Lt(MinX) || hi.Gt(MaxX) {
			revert.Throw(revert.ErrCryptoSwapInvalidInput)
		}
		if belowRatio(hi, lo) {
			return zero, false
		}
		// d_ = min(max(dSeed, 2 * sqrt(hi * lo)), hi + lo)
		p := fp.Mul(hi, lo)
		s := fp.Sqrt(&p)
		cold := fp.Mul(&two, &s)
		mx := fp.Max(dSeed, &cold)
		sum := fp.Add(hi, lo)
		d = fp.Min(&mx, &sum)
		for range SeededMaxIter {
			dPrev := d
			if d.IsZero() {
				break
			}
			d = newtonDStep(ann, gamma, hi, lo, &d)
			if converged(&d, &dPrev) {
				if _, inDomain := classifyD(gamma, hi, lo, &d); inDomain {
					return d, true
				}
				break
			}
		}
	}
	return TryGetD(ann, gamma, x0, x1)
}

// classifyD is the verdict on a settled iterate: the x/D band (0, false), then the [MinD, MaxD] band (d, false).
//
// port of CryptoSwapMath._classifyD.
func classifyD(gamma, hi, lo, d *uint256.Int) (uint256.Int, bool) {
	limMul := LimMul(gamma)
	lower := fp.Div(&wadSq, &two)
	lower = fp.Div(&lower, &limMul)
	upper := fp.Div(&limMul, &two)
	f0 := fp.Mul(hi, wad)
	f0 = fp.Div(&f0, d)
	f1 := fp.Mul(lo, wad)
	f1 = fp.Div(&f1, d)
	if f0.Lt(&lower) || f0.Gt(&upper) || f1.Lt(&lower) || f1.Gt(&upper) {
		return zero, false
	}
	if d.Lt(MinD) || d.Gt(MaxD) {
		return *d, false
	}
	return *d, true
}

// newtonDStep is one newton_D step, K0 carried at WAD².
//
// port of CryptoSwapMath._newtonDStep.
func newtonDStep(ann, gamma, hi, lo, d *uint256.Int) uint256.Int {
	s := fp.Add(hi, lo)
	// k0 = (4 * WAD_SQ).fullMulDiv(hi, d).fullMulDiv(lo, d)
	k0 := fp.FullMulDiv(&fourWadSq, hi, d)
	k0 = fp.FullMulDiv(&k0, lo, d)

	// g1k0Base = (gamma + WAD) * WAD; g1k0 = |g1k0Base − K0| + 1
	g1k0Base := fp.Add(gamma, wad)
	g1k0Base = fp.Mul(&g1k0Base, wad)
	var g1k0 uint256.Int
	if g1k0Base.Gt(&k0) {
		g1k0 = fp.Sub(&g1k0Base, &k0)
	} else {
		g1k0 = fp.Sub(&k0, &g1k0Base)
	}
	g1k0 = fp.Add(&g1k0, &one)

	// mul1 = WAD.fullMulDiv(d, gamma).fullMulDiv(g1k0, gamma * WAD).fullMulDiv(g1k0 * A_MULTIPLIER, ann * WAD)
	mul1 := fp.FullMulDiv(wad, d, gamma)
	gw := fp.Mul(gamma, wad)
	mul1 = fp.FullMulDiv(&mul1, &g1k0, &gw)
	ga := fp.Mul(&g1k0, &aMul)
	aw := fp.Mul(ann, wad)
	mul1 = fp.FullMulDiv(&mul1, &ga, &aw)

	// mul2 = (4 * WAD).fullMulDiv(k0, g1k0)
	mul2 := fp.FullMulDiv(&fourWad, &k0, &g1k0)
	// negFPrime = s + s.fullMulDiv(mul2, WAD) + mul1.fullMulDiv(2 * WAD, k0) - mul2.fullMulDiv(d, WAD)
	t1 := fp.FullMulDiv(&s, &mul2, wad)
	negFPrime := fp.Add(&s, &t1)
	t2 := fp.FullMulDiv(&mul1, &twoWad, &k0)
	negFPrime = fp.Add(&negFPrime, &t2)
	t3 := fp.FullMulDiv(&mul2, d, wad)
	negFPrime = fp.Sub(&negFPrime, &t3)

	// dPlus = d.fullMulDiv(negFPrime + s, negFPrime); dMinus = d.fullMulDiv(d, negFPrime)
	ns := fp.Add(&negFPrime, &s)
	dPlus := fp.FullMulDiv(d, &ns, &negFPrime)
	dMinus := fp.FullMulDiv(d, d, &negFPrime)
	// corr = d.fullMulDiv(mul1, negFPrime) / WAD
	corr := fp.FullMulDiv(d, &mul1, &negFPrime)
	corr = fp.Div(&corr, wad)
	if wadSq.Gt(&k0) {
		w := fp.Sub(&wadSq, &k0)
		c := fp.FullMulDiv(&corr, &w, &k0)
		dMinus = fp.Add(&dMinus, &c)
	} else {
		w := fp.Sub(&k0, &wadSq)
		c := fp.FullMulDiv(&corr, &w, &k0)
		dMinus = fp.Sub(&dMinus, &c)
	}
	if dPlus.Gt(&dMinus) {
		return fp.Sub(&dPlus, &dMinus)
	}
	t := fp.Sub(&dMinus, &dPlus)
	return fp.Div(&t, &two)
}

// GetY is the balance y on the invariant d given the other balance x; CryptoSwapInvalidInput where TryGetY fails
// as a value.
//
// port of CryptoSwapMath._getY.
func GetY(ann, gamma, x, d *uint256.Int) uint256.Int {
	y, ok := TryGetY(ann, gamma, x, d)
	if !ok {
		revert.Throw(revert.ErrCryptoSwapInvalidInput)
	}
	return y
}

// TryGetY is the cold Newton get_y: the d range, the k0i drift bound and the y/D band fail as (0, false); the
// parameter range and non-convergence revert.
//
// port of CryptoSwapMath._tryGetY.
func TryGetY(ann, gamma, x, d *uint256.Int) (y uint256.Int, ok bool) {
	checkParams(ann, gamma)
	if d.Lt(MinD) || d.Gt(MaxD) {
		return zero, false
	}
	limMul := LimMul(gamma)
	k0i := fp.FullMulDiv(&twoWad, x, d)
	if k0iOut(&k0i, &limMul) {
		return zero, false
	}
	// y_ = d.fullMulDiv(d, x * 4)
	x4 := fp.Mul(x, &four)
	y = fp.FullMulDiv(d, d, &x4)
	convergenceLimit := convergenceLimitOf(x, d)
	for range MaxIter {
		yPrev := y
		var skip bool
		y, skip = newtonYStep(ann, gamma, x, d, &k0i, &y)
		if skip {
			continue
		}
		if accepted, done := yConverged(&y, &yPrev, &convergenceLimit, d, &limMul); done {
			if !accepted {
				return zero, false
			}
			return y, true
		}
	}
	revert.Throw(revert.ErrCryptoSwapConvergence)
	return zero, false
}

// k0iOut is the drift gate `k0i < 10**36 / limMul || k0i > limMul`.
func k0iOut(k0i, limMul *uint256.Int) bool {
	floor := fp.Div(&wadSq, limMul)
	return k0i.Lt(&floor) || k0i.Gt(limMul)
}

// yBandOut is the post-Newton band `frac < 10**36 / 2 / limMul || frac > limMul / 2`.
func yBandOut(frac, limMul *uint256.Int) bool {
	lower := fp.Div(&wadSq, &two)
	lower = fp.Div(&lower, limMul)
	upper := fp.Div(limMul, &two)
	return frac.Lt(&lower) || frac.Gt(&upper)
}

// convergenceLimitOf is `max(max(x / 10**14, d / 10**14), 100)`.
func convergenceLimitOf(x, d *uint256.Int) uint256.Int {
	a := fp.Div(x, &tenPow14)
	b := fp.Div(d, &tenPow14)
	m := fp.Max(&a, &b)
	return fp.Max(&m, &hundred)
}

// yConverged is the get_y loop's convergence test `diff < max(convergenceLimit, y_ / 10**14)` and, once it
// passes (done), the y/D band's verdict on y (accepted).
func yConverged(y, yPrev, convergenceLimit, d, limMul *uint256.Int) (accepted, done bool) {
	diff := absDiff(y, yPrev)
	yt := fp.Div(y, &tenPow14)
	lim := fp.Max(convergenceLimit, &yt)
	if !diff.Lt(&lim) {
		return false, false
	}
	frac := fp.Mul(y, wad)
	frac = fp.Div(&frac, d)
	return !yBandOut(&frac, limMul), true
}

// LimMul is get_y's drift limit: 100·WAD, tightened by MaxGammaSmall/gamma above MaxGammaSmall.
//
// port of CryptoSwapMath._limMul.
func LimMul(gamma *uint256.Int) uint256.Int {
	limMul := hundredWad
	if gamma.Gt(MaxGammaSmall) {
		limMul = fp.Mul(&limMul, MaxGammaSmall)
		limMul = fp.Div(&limMul, gamma)
	}
	return limMul
}

// GetYSeeded is TryGetYSeeded reverting CryptoSwapInvalidInput where it fails as a value.
//
// port of CryptoSwapMath._getYSeeded.
func GetYSeeded(ann, gamma, x, d, ySeed *uint256.Int) uint256.Int {
	y, ok := TryGetYSeeded(ann, gamma, x, d, ySeed)
	if !ok {
		revert.Throw(revert.ErrCryptoSwapInvalidInput)
	}
	return y
}

// TryGetYSeeded is TryGetY warm-started at ySeed (0: cold); a miss within SeededMaxIter, or a seed above
// K0 = 1 + gamma/2, re-solves cold.
//
// port of CryptoSwapMath._tryGetYSeeded.
func TryGetYSeeded(ann, gamma, x, d, ySeed *uint256.Int) (y uint256.Int, ok bool) {
	checkParams(ann, gamma)
	if d.Lt(MinD) || d.Gt(MaxD) {
		return zero, false
	}
	if !ySeed.IsZero() {
		limMul := LimMul(gamma)
		k0i := fp.FullMulDiv(&twoWad, x, d)
		if k0iOut(&k0i, &limMul) {
			return zero, false
		}
		convergenceLimit := convergenceLimitOf(x, d)
		// if ((k0i * 2).fullMulDiv(ySeed, d) > WAD + gamma / 2) return _tryGetY(...)
		k2 := fp.Mul(&k0i, &two)
		k0 := fp.FullMulDiv(&k2, ySeed, d)
		cap := halfGammaCap(gamma)
		if k0.Gt(&cap) {
			return TryGetY(ann, gamma, x, d)
		}
		y = *ySeed
		for range SeededMaxIter {
			yPrev := y
			var skip bool
			y, skip = newtonYStep(ann, gamma, x, d, &k0i, &y)
			if skip {
				continue
			}
			if accepted, done := yConverged(&y, &yPrev, &convergenceLimit, d, &limMul); done {
				if !accepted {
					return zero, false
				}
				return y, true
			}
		}
	}
	return TryGetY(ann, gamma, x, d)
}

// halfGammaCap is `WAD + gamma / 2`, the K0 ceiling of a get_y iterate.
func halfGammaCap(gamma *uint256.Int) uint256.Int {
	h := fp.Div(gamma, &two)
	return fp.Add(wad, &h)
}

// GetYAnalytic is GetYSeeded from the Cardano analytic root.
//
// port of CryptoSwapMath.getYAnalytic.
func GetYAnalytic(ann, gamma, x, d *uint256.Int) uint256.Int {
	seed := CardanoYSeed(ann, gamma, x, d)
	return GetYSeeded(ann, gamma, x, d, &seed)
}

// TryGetYAnalytic is TryGetYSeeded from the Cardano analytic root.
//
// port of CryptoSwapMath.tryGetYAnalytic and _tryGetYAnalytic.
func TryGetYAnalytic(ann, gamma, x, d *uint256.Int) (uint256.Int, bool) {
	seed := CardanoYSeed(ann, gamma, x, d)
	return TryGetYSeeded(ann, gamma, x, d, &seed)
}

// CardanoYSeed is the Cardano root of the fixed-D get_y cubic as a Newton seed, 0 on any gate.
//
// port of CryptoSwapMath._cardanoYSeed.
func CardanoYSeed(ann, gamma, x, d *uint256.Int) uint256.Int {
	if x.IsZero() || d.Lt(MinD) || d.Gt(MaxD) {
		return zero
	}
	xr := fp.FullMulDiv(x, wad, d)
	if xr.Lt(&wadOver128) || xr.Gt(&eightWad) {
		return zero
	}
	b, c, e := cardanoCoeffs(ann, gamma, &xr)
	yWad := cardanoRoot(&b, &c, &e)
	// if (yWad <= 0) return 0
	if yWad.IsZero() || yWad.Sign() < 0 {
		return zero
	}
	yu := fp.ToUint256(&yWad)
	return fp.FullMulDiv(&yu, d, wad)
}

// cardanoCoeffs is the monic cubic Y³ + b·Y² + c·Y + e, signed WAD words.
//
// port of CryptoSwapMath._cardanoCoeffs.
func cardanoCoeffs(ann, gamma, xr *uint256.Int) (b, c, e uint256.Int) {
	g1 := fp.Add(wad, gamma)
	// n4a = ann * (gamma * gamma) / (A_MULTIPLIER * WAD)
	gg := fp.Mul(gamma, gamma)
	n4a := fp.Mul(ann, &gg)
	n4a = fp.Div(&n4a, &aMulWad)
	// den2 = 16 * xr.fullMulDiv(xr, WAD); den3 = den2.fullMulDiv(4 * xr, WAD)
	xx := fp.FullMulDiv(xr, xr, wad)
	den2 := fp.Mul(&sixteen, &xx)
	x4 := fp.Mul(&four, xr)
	den3 := fp.FullMulDiv(&den2, &x4, wad)

	// numB = toInt256(n4a) - toInt256(4 * xr.fullMulDiv(WAD + 2 * g1, WAD))
	n4aI := fp.ToInt256(&n4a)
	g2 := fp.Mul(&two, &g1)
	wg := fp.Add(wad, &g2)
	xg := fp.FullMulDiv(xr, &wg, wad)
	xg4 := fp.Mul(&four, &xg)
	xg4I := fp.ToInt256(&xg4)
	numB := fp.SSub(&n4aI, &xg4I)
	// b_ = numB * IWAD / toInt256(den2)
	den2I := fp.ToInt256(&den2)
	b = fp.SMul(&numB, &iwad)
	b = fp.SDiv(&b, &den2I)

	// numC = toInt256(g1.fullMulDiv(2 * WAD + g1, WAD)); numC = numC + toInt256(n4a) * (toInt256(xr) - IWAD) / IWAD
	w2g := fp.Add(&twoWad, &g1)
	gc := fp.FullMulDiv(&g1, &w2g, wad)
	numC := fp.ToInt256(&gc)
	n4aI2 := fp.ToInt256(&n4a)
	xrI := fp.ToInt256(xr)
	xm := fp.SSub(&xrI, &iwad)
	t := fp.SMul(&n4aI2, &xm)
	t = fp.SDiv(&t, &iwad)
	numC = fp.SAdd(&numC, &t)
	// c_ = numC * IWAD / toInt256(den2)
	den2I2 := fp.ToInt256(&den2)
	c = fp.SMul(&numC, &iwad)
	c = fp.SDiv(&c, &den2I2)

	// e_ = -toInt256(g1.fullMulDiv(g1, den3))
	ge := fp.FullMulDiv(&g1, &g1, &den3)
	geI := fp.ToInt256(&ge)
	e = fp.Neg(&geI)
	return b, c, e
}

// cardanoRoot is Cardano on the depressed cubic, gated on p > 0 (≤ 0: gated), signed WAD words.
//
// port of CryptoSwapMath._cardanoRoot.
func cardanoRoot(b, c, e *uint256.Int) uint256.Int {
	// bSq = b * b / IWAD; p = c - bSq / 3
	bSq := fp.SMul(b, b)
	bSq = fp.SDiv(&bSq, &iwad)
	b3 := fp.SDiv(&bSq, &three)
	p := fp.SSub(c, &b3)
	// if (p < 1e6) return 0
	if p.Slt(&millionI) {
		return zero
	}
	// q = 2 * (bSq * b / IWAD) / 27 - (b * c / IWAD) / 3 + e
	t := fp.SMul(&bSq, b)
	t = fp.SDiv(&t, &iwad)
	t = fp.SMul(&two, &t)
	t = fp.SDiv(&t, &twentySeven)
	bc := fp.SMul(b, c)
	bc = fp.SDiv(&bc, &iwad)
	bc = fp.SDiv(&bc, &three)
	q := fp.SSub(&t, &bc)
	q = fp.SAdd(&q, e)

	// pAbs = toUint256(p); qAbs = toUint256(q < 0 ? -q : q)
	pAbs := fp.ToUint256(&p)
	var qAbs uint256.Int
	if q.Sign() < 0 {
		nq := fp.Neg(&q)
		qAbs = fp.ToUint256(&nq)
	} else {
		qAbs = fp.ToUint256(&q)
	}
	// delta = (qAbs * qAbs / WAD) / 4 + (pAbs * pAbs / 27).fullMulDiv(pAbs, 1e36)
	qq := fp.Mul(&qAbs, &qAbs)
	qq = fp.Div(&qq, wad)
	qq = fp.Div(&qq, &four)
	pp := fp.Mul(&pAbs, &pAbs)
	pp = fp.Div(&pp, &twentySeven)
	pp = fp.FullMulDiv(&pp, &pAbs, &wadSq)
	delta := fp.Add(&qq, &pp)
	s := fp.SqrtWad(&delta)

	// u = toInt256(cbrtWad(qAbs / 2 + s)); if (q > 0) u = -u
	qh := fp.Div(&qAbs, &two)
	qh = fp.Add(&qh, &s)
	cr := fp.CbrtWad(&qh)
	u := fp.ToInt256(&cr)
	if q.Sign() > 0 {
		u = fp.Neg(&u)
	}
	if u.IsZero() {
		return zero
	}
	// t = u + (-p * IWAD) / (3 * u); yWad_ = t - b / 3
	np := fp.Neg(&p)
	np = fp.SMul(&np, &iwad)
	u3 := fp.SMul(&three, &u)
	v := fp.SDiv(&np, &u3)
	tt := fp.SAdd(&u, &v)
	b3b := fp.SDiv(b, &three)
	return fp.SSub(&tt, &b3b)
}

// newtonYStep is one newton_y step; skip reports a round that moved y without a Newton step (the caller skips its
// convergence check).
//
// port of CryptoSwapMath._newtonYStep.
func newtonYStep(ann, gamma, x, d, k0i, y *uint256.Int) (yNext uint256.Int, skip bool) {
	// k0 = (k0i * 2).fullMulDiv(y, d)
	k2 := fp.Mul(k0i, &two)
	k0 := fp.FullMulDiv(&k2, y, d)
	cap := halfGammaCap(gamma)
	if k0.Gt(&cap) {
		return coldYSeed(x, d), true
	}
	s := fp.Add(x, y)

	// g1k0 = gamma + WAD - k0 + 1
	g1k0 := fp.Add(gamma, wad)
	g1k0 = fp.Sub(&g1k0, &k0)
	g1k0 = fp.Add(&g1k0, &one)
	// mul1 = WAD.fullMulDiv(d, gamma).fullMulDiv(g1k0, gamma).fullMulDiv(g1k0 * A_MULTIPLIER, ann)
	mul1 := fp.FullMulDiv(wad, d, gamma)
	mul1 = fp.FullMulDiv(&mul1, &g1k0, gamma)
	ga := fp.Mul(&g1k0, &aMul)
	mul1 = fp.FullMulDiv(&mul1, &ga, ann)
	// mul2 = WAD + (2 * WAD).fullMulDiv(k0, g1k0)
	m2 := fp.FullMulDiv(&twoWad, &k0, &g1k0)
	mul2 := fp.Add(wad, &m2)

	// yfPrime = WAD * y + s * mul2 + mul1; dyfPrime = d * mul2
	yfPrime := fp.Mul(wad, y)
	sm := fp.Mul(&s, &mul2)
	yfPrime = fp.Add(&yfPrime, &sm)
	yfPrime = fp.Add(&yfPrime, &mul1)
	dyfPrime := fp.Mul(d, &mul2)
	if yfPrime.Lt(&dyfPrime) {
		return fp.Div(y, &two), true
	}
	yfPrime = fp.Sub(&yfPrime, &dyfPrime)
	if yfPrime.Lt(y) {
		return coldYSeed(x, d), true
	}
	fPrime := fp.Div(&yfPrime, y)

	// yMinus = mul1 / fPrime; yPlus = (yfPrime + WAD * d) / fPrime + yMinus.fullMulDiv(WAD, k0)
	yMinus := fp.Div(&mul1, &fPrime)
	wd := fp.Mul(wad, d)
	yPlus := fp.Add(&yfPrime, &wd)
	yPlus = fp.Div(&yPlus, &fPrime)
	ym := fp.FullMulDiv(&yMinus, wad, &k0)
	yPlus = fp.Add(&yPlus, &ym)
	// yMinus += WAD * s / fPrime
	ws := fp.Mul(wad, &s)
	ws = fp.Div(&ws, &fPrime)
	yMinus = fp.Add(&yMinus, &ws)

	if yPlus.Lt(&yMinus) {
		return fp.Div(y, &two), false
	}
	return fp.Sub(&yPlus, &yMinus), false
}

// coldYSeed is get_y's cold seed `d.fullMulDiv(d, x * 4)`.
func coldYSeed(x, d *uint256.Int) uint256.Int {
	x4 := fp.Mul(x, &four)
	return fp.FullMulDiv(d, d, &x4)
}

// GetP is the spot price of coin 1 in coin 0 (WAD, before the price scale): Curve get_p.
//
// port of CryptoSwapMath._getP.
func GetP(ann, gamma, x0, x1, d *uint256.Int) uint256.Int {
	if d.Lt(MinD) || d.Gt(MaxD) {
		revert.Throw(revert.ErrCryptoSwapInvalidInput)
	}
	// k0 = (4 * x0).fullMulDiv(x1, d).fullMulDiv(10 ** 36, d)
	x04 := fp.Mul(&four, x0)
	k0 := fp.FullMulDiv(&x04, x1, d)
	k0 = fp.FullMulDiv(&k0, &wadSq, d)
	// gk0 = (2 * k0).fullMulDiv(k0, 1e36).fullMulDiv(k0, 1e36) + (gamma + WAD) * (gamma + WAD)
	//       - k0.fullMulDiv(k0, 1e36).fullMulDiv(2 * gamma + 3 * WAD, WAD)
	k02 := fp.Mul(&two, &k0)
	a := fp.FullMulDiv(&k02, &k0, &wadSq)
	a = fp.FullMulDiv(&a, &k0, &wadSq)
	gw := fp.Add(gamma, wad)
	gw2 := fp.Add(gamma, wad)
	g2 := fp.Mul(&gw, &gw2)
	gk0 := fp.Add(&a, &g2)
	sq := fp.FullMulDiv(&k0, &k0, &wadSq)
	tg := fp.Mul(&two, gamma)
	tg = fp.Add(&tg, &threeWad)
	sq = fp.FullMulDiv(&sq, &tg, wad)
	gk0 = fp.Sub(&gk0, &sq)
	// nnag2 = ann.fullMulDiv(gamma * gamma, A_MULTIPLIER)
	gg := fp.Mul(gamma, gamma)
	nnag2 := fp.FullMulDiv(ann, &gg, &aMul)
	// denominator = gk0 + nnag2.fullMulDiv(x0, d).fullMulDiv(k0, 1e36)
	dn := fp.FullMulDiv(&nnag2, x0, d)
	dn = fp.FullMulDiv(&dn, &k0, &wadSq)
	denominator := fp.Add(&gk0, &dn)
	// numeratorInner = gk0 + nnag2.fullMulDiv(x1, d).fullMulDiv(k0, 1e36)
	nm := fp.FullMulDiv(&nnag2, x1, d)
	nm = fp.FullMulDiv(&nm, &k0, &wadSq)
	numeratorInner := fp.Add(&gk0, &nm)
	// p_ = x0.fullMulDiv(numeratorInner, x1).fullMulDiv(WAD, denominator)
	p := fp.FullMulDiv(x0, &numeratorInner, x1)
	return fp.FullMulDiv(&p, wad, &denominator)
}

// GetPUnit is GetP on a point given per unit of D, with its K0 and 4·A·gamma² already held.
//
// port of CryptoSwapMath._getPUnit.
func GetPUnit(gamma, nnag2, k0, u0, u1 *uint256.Int) uint256.Int {
	k36 := fp.Mul(k0, wad)
	k2 := fp.FullMulDiv(&k36, &k36, &wadSq)
	// gk0 = (2 * k2).fullMulDiv(k36, WAD_SQ) + (gamma + WAD) * (gamma + WAD) - k2.fullMulDiv(2 * gamma + 3 * WAD, WAD)
	k22 := fp.Mul(&two, &k2)
	a := fp.FullMulDiv(&k22, &k36, &wadSq)
	gw := fp.Add(gamma, wad)
	gw2 := fp.Add(gamma, wad)
	g2 := fp.Mul(&gw, &gw2)
	gk0 := fp.Add(&a, &g2)
	tg := fp.Mul(&two, gamma)
	tg = fp.Add(&tg, &threeWad)
	sq := fp.FullMulDiv(&k2, &tg, wad)
	gk0 = fp.Sub(&gk0, &sq)
	nnag2k0 := fp.FullMulDiv(nnag2, &k36, &wadSq)
	dn := fp.FullMulDiv(&nnag2k0, u0, wad)
	denominator := fp.Add(&gk0, &dn)
	nm := fp.FullMulDiv(&nnag2k0, u1, wad)
	numeratorInner := fp.Add(&gk0, &nm)
	p := fp.FullMulDiv(u0, &numeratorInner, u1)
	return fp.FullMulDiv(&p, wad, &denominator)
}

// GetXcp is D / (2·√priceScale) in WAD: Curve get_xcp.
//
// port of CryptoSwapMath._getXcp.
func GetXcp(d, priceScale *uint256.Int) uint256.Int {
	if priceScale.IsZero() {
		revert.Throw(revert.ErrCryptoSwapInvalidInput)
	}
	// xcp_ = d * WAD / 2 / sqrt(WAD * priceScale)
	x := fp.Mul(d, wad)
	x = fp.Div(&x, &two)
	wp := fp.Mul(wad, priceScale)
	s := fp.Sqrt(&wp)
	return fp.Div(&x, &s)
}

// GetFeeRate is twocrypto-ng's imbalance-scaled fee in pips, rounded up.
//
// port of CryptoSwapMath._getFeeRate.
func GetFeeRate(midFeePips, outFeePips, feeGamma, x0, x1 *uint256.Int) uint256.Int {
	b := fp.Add(x0, x1)
	if b.IsZero() {
		revert.Throw(revert.ErrCryptoSwapInvalidInput)
	}
	// k = (4 * WAD).fullMulDiv(x0, b).fullMulDiv(x1, b)
	k := fp.FullMulDiv(&fourWad, x0, &b)
	k = fp.FullMulDiv(&k, x1, &b)
	// f = feeGamma.fullMulDiv(WAD, feeGamma + (WAD - k))
	wk := fp.Sub(wad, &k)
	den := fp.Add(feeGamma, &wk)
	f := fp.FullMulDiv(feeGamma, wad, &den)
	// feePips_ = (midFeePips * f + outFeePips * (WAD - f) + WAD - 1) / WAD
	a := fp.Mul(midFeePips, &f)
	wf := fp.Sub(wad, &f)
	o := fp.Mul(outFeePips, &wf)
	n := fp.Add(&a, &o)
	n = fp.Add(&n, wad)
	n = fp.Sub(&n, &one)
	return fp.Div(&n, wad)
}

// idx is a `uint256[2] memory` index: Panic(0x32) past the array.
func idx(i uint8) uint8 {
	if i > 1 {
		revert.Throw(revert.Panic(revert.PanicArrayIndex))
	}
	return i
}

// GetDynamicFeePips is the dynamic fee for a gross exact-in dx of coin i, on the fee-free post-swap balances at
// the cached d; an unpriceable post-state is outFeePips.
//
// port of CryptoSwapMath._getDynamicFeePips.
func GetDynamicFeePips(st *State, i uint8, dx, midFeePips, outFeePips, feeGamma *uint256.Int) uint256.Int {
	if i > 1 {
		revert.Throw(revert.ErrCryptoSwapInvalidCoin)
	}
	bal := [2]uint256.Int{st.Reserve0, st.Reserve1}
	bal[i] = fp.Add(&bal[i], dx)
	xi := toValueUnit(&bal[i], i, st)
	y, ok := TryGetY(&st.Ann, &st.Gamma, &xi, &st.D)
	if !ok {
		return *outFeePips
	}
	return GetFeeRate(midFeePips, outFeePips, feeGamma, &xi, &y)
}

// GetDy is TryGetDy reverting CryptoSwapInvalidSolve where it refuses.
//
// port of CryptoSwapMath._getDy.
func GetDy(st *State, i, j uint8, dx *uint256.Int) uint256.Int {
	dy, ok := TryGetDy(st, i, j, dx)
	if !ok {
		revert.Throw(revert.ErrCryptoSwapInvalidSolve)
	}
	return dy
}

// checkCoins is `if (i == j || i > 1 || j > 1) revert CryptoSwapInvalidCoin()`.
func checkCoins(i, j uint8) {
	if i == j || i > 1 || j > 1 {
		revert.Throw(revert.ErrCryptoSwapInvalidCoin)
	}
}

// TryGetDy is the fee-free exact-in leg priced on a D freshly solved from st's reserves (never st.D).
//
// port of CryptoSwapMath.tryGetDy.
func TryGetDy(st *State, i, j uint8, dx *uint256.Int) (uint256.Int, bool) {
	checkCoins(i, j)
	d, solved := TrySolveReserveD(st)
	if !solved {
		return zero, false
	}
	return tryGetDyAtD(st, i, j, dx, &d)
}

// TryGetDyOn is TryGetDy on an invariant the caller already solved from st's reserves.
//
// port of CryptoSwapMath.tryGetDyOn.
func TryGetDyOn(st *State, i, j uint8, dx, reserveD *uint256.Int) (uint256.Int, bool) {
	checkCoins(i, j)
	return tryGetDyAtD(st, i, j, dx, reserveD)
}

// tryGetDyAtD is TryGetDy's pricing on a caller-solved d.
//
// port of CryptoSwapMath._tryGetDyAtD.
func tryGetDyAtD(st *State, i, j uint8, dx, d *uint256.Int) (uint256.Int, bool) {
	bal := [2]uint256.Int{st.Reserve0, st.Reserve1}
	bal[idx(i)] = fp.Add(&bal[i], dx)
	xi := toValueUnit(&bal[i], i, st)
	xj := toValueUnit(&bal[idx(j)], j, st)
	y, okY := TryGetY(&st.Ann, &st.Gamma, &xi, d)
	if !okY {
		return zero, false
	}
	if y.Gt(&xj) {
		return zero, false
	}
	diff := fp.Sub(&xj, &y)
	if diff.IsZero() {
		return zero, true
	}
	dm := fp.Sub(&diff, &one)
	return fromValueUnit(&dm, j, st), true
}

// TryDyAtY is tryGetDyAtD on a y the caller solved for the post-leg IN balance and invariant.
//
// port of CryptoSwapMath._tryDyAtY.
func TryDyAtY(st *State, i, j uint8, dx, y *uint256.Int) (uint256.Int, bool) {
	bal := [2]uint256.Int{st.Reserve0, st.Reserve1}
	bal[idx(i)] = fp.Add(&bal[i], dx)
	xj := toValueUnit(&bal[idx(j)], j, st)
	if y.Gt(&xj) {
		return zero, false
	}
	diff := fp.Sub(&xj, y)
	if diff.IsZero() {
		return zero, true
	}
	dm := fp.Sub(&diff, &one)
	return fromValueUnit(&dm, j, st), true
}

// TrySolveReserveD solves D for st's current reserves; outside [MinX, MaxX] or the solve's domain it fails as a
// value.
//
// port of CryptoSwapMath._trySolveReserveD.
func TrySolveReserveD(st *State) (uint256.Int, bool) {
	x0 := toValueUnit(&st.Reserve0, 0, st)
	x1 := toValueUnit(&st.Reserve1, 1, st)
	hi := fp.Max(&x0, &x1)
	if hi.Lt(MinX) || hi.Gt(MaxX) {
		return zero, false
	}
	return TryGetD(&st.Ann, &st.Gamma, &x0, &x1)
}

// GetDx is the floored raw input of coin i for a raw output dy of coin j, on st.D as given (Curve get_dx).
//
// port of CryptoSwapMath._getDx.
func GetDx(st *State, i, j uint8, dy *uint256.Int) uint256.Int {
	checkCoins(i, j)
	bal := [2]uint256.Int{st.Reserve0, st.Reserve1}
	if !dy.Lt(&bal[j]) {
		revert.Throw(revert.ErrCryptoSwapInvalidSolve)
	}
	bal[j] = fp.Sub(&bal[j], dy)
	xi := toValueUnit(&bal[i], i, st)
	xj := toValueUnit(&bal[j], j, st)
	y := GetY(&st.Ann, &st.Gamma, &xj, &st.D)
	if y.Lt(&xi) {
		revert.Throw(revert.ErrCryptoSwapInvalidSolve)
	}
	v := fp.Sub(&y, &xi)
	return fromValueUnit(&v, i, st)
}

// toValueUnit scales a raw balance of coin into the WAD value unit (coin 1 by the price scale; floor).
//
// port of CryptoSwapMath._toValueUnit.
func toValueUnit(bal *uint256.Int, coin uint8, st *State) uint256.Int {
	if coin == 0 {
		return fp.Mul(bal, &st.Precision0)
	}
	v := fp.Mul(bal, &st.Precision1)
	return fp.FullMulDiv(&v, &st.PriceScale, wad)
}

// fromValueUnit converts a WAD value-unit amount of coin back into raw units (floor).
//
// port of CryptoSwapMath._fromValueUnit.
func fromValueUnit(value *uint256.Int, coin uint8, st *State) uint256.Int {
	if coin == 0 {
		return fp.Div(value, &st.Precision0)
	}
	v := fp.FullMulDiv(value, wad, &st.PriceScale)
	return fp.Div(&v, &st.Precision1)
}
