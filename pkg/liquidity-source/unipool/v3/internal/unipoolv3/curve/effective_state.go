package curve

import (
	"github.com/holiman/uint256"

	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
)

// UniPoolPairEffectiveState: the price → reserves inversion on the live invariant (the fast closed-probe tier, the
// canonical lattice, the bisection tier).

// The tier constants.
const (
	maxBisect        = 256
	fastWalkCap      = 32
	fastBracketCap   = 32
	fastWalkRetryCap = 64
	fastBackoffCap   = 64
	fastFalsiCap     = 64
	fastNudgeCap     = 6
	canonShift       = 28
)

var (
	priceTolWad       = u64(1_000_000)           // PRICE_TOL_WAD, 1e-12
	positioningTolWad = u64(1_000_000_000)       // POSITIONING_TOL_WAD, 1e-9
	fastTolDiv        = u64(100_000_000_000_000) // FAST_TOL_DIV, 1e14
	canonGuessTolDiv  = u64(10_000_000_000)      // CANON_GUESS_TOL_DIV, 1e10
	billion           = u64(1_000_000_000)       // the nudge step's 1e9
	fortyNinetySix    = u64(4096)                // the walk-down step divisor
	fiveTwelve        = u64(512)                 // the bracketing step divisor
	five              = u64(5)
	BracketLoDiv      = u64(64) // BRACKET_LO_DIV
	BracketHiMul      = u64(4)  // BRACKET_HI_MUL
	bracketFloorNum   = u64(3)
	bracketFloorDen   = u64(2)
	fourAMul          = u64(40_000) // 4 * A_MULTIPLIER
)

// BracketLo is the lower end of the x0 the reconstruction solves in, and its price.
//
// port of UniPoolPairEffectiveState.bracketLo.
func BracketLo(steps *Steps, ann, gamma, d *uint256.Int) (lo, pLo uint256.Int) {
	if steps.memo == nil {
		return bracketLo(steps, ann, gamma, d)
	}
	e, c := steps.lookup(memoBracketLo, ann, gamma, d, false, &[3]uint256.Int{})
	if e != nil {
		return e.out[0], e.out[1]
	}
	lo, pLo = bracketLo(steps, ann, gamma, d)
	steps.record(&c, true, &lo, &pLo, nil)
	return lo, pLo
}

// bracketLo is BracketLo's solve, which a Memo replays.
func bracketLo(steps *Steps, ann, gamma, d *uint256.Int) (lo, pLo uint256.Int) {
	dl := fp.Div(d, &BracketLoDiv)
	floor := BracketFloor(gamma, d)
	lo = fp.Max(&dl, &floor)
	seed := CardanoYSeed(ann, gamma, &lo, d)
	yLo := GetYSeeded(steps, ann, gamma, &lo, d, &seed)
	return lo, GetP(ann, gamma, &lo, &yLo, d)
}

// BracketHi is the upper end of the x0 the reconstruction solves in, and its price.
//
// port of UniPoolPairEffectiveState.bracketHi.
func BracketHi(steps *Steps, ann, gamma, d *uint256.Int) (hi, pHi uint256.Int) {
	if steps.memo == nil {
		return bracketHi(steps, ann, gamma, d)
	}
	e, c := steps.lookup(memoBracketHi, ann, gamma, d, false, &[3]uint256.Int{})
	if e != nil {
		return e.out[0], e.out[1]
	}
	hi, pHi = bracketHi(steps, ann, gamma, d)
	steps.record(&c, true, &hi, &pHi, nil)
	return hi, pHi
}

// bracketHi is BracketHi's solve, which a Memo replays.
func bracketHi(steps *Steps, ann, gamma, d *uint256.Int) (hi, pHi uint256.Int) {
	floor := BracketFloor(gamma, d)
	hi = fp.Mul(d, &BracketHiMul)
	yHi, ok := TryGetYAnalytic(steps, ann, gamma, &hi, d)
	if !ok || yHi.Lt(&floor) {
		seedF := CardanoYSeed(ann, gamma, &floor, d)
		hi = GetYSeeded(steps, ann, gamma, &floor, d, &seedF)
		seedH := CardanoYSeed(ann, gamma, &hi, d)
		yHi = GetYSeeded(steps, ann, gamma, &hi, d, &seedH)
	}
	return hi, GetP(ann, gamma, &hi, &yHi, d)
}

// CanonicalBracket is both ends priced on the cold get_y the canonical bisection probes with.
//
// port of UniPoolPairEffectiveState._canonicalBracket.
func CanonicalBracket(steps *Steps, ann, gamma, d *uint256.Int) (lo, hi, pLo, pHi uint256.Int) {
	floor := BracketFloor(gamma, d)
	dl := fp.Div(d, &BracketLoDiv)
	lo = fp.Max(&dl, &floor)
	pLo = priceAt(steps, ann, gamma, d, &lo)
	hi = fp.Mul(d, &BracketHiMul)
	yHi, ok := TryGetY(steps, ann, gamma, &hi, d)
	if !ok || yHi.Lt(&floor) {
		hi = GetY(steps, ann, gamma, &floor, d)
		yHi = GetY(steps, ann, gamma, &hi, d)
	}
	pHi = GetP(ann, gamma, &hi, &yHi, d)
	return lo, hi, pLo, pHi
}

// BracketFloor is TryGetY's balance floor D·1e36/2/limMul widened by 3/2.
//
// port of UniPoolPairEffectiveState._bracketFloor.
func BracketFloor(gamma, d *uint256.Int) uint256.Int {
	// d.fullMulDiv(BRACKET_FLOOR_NUM * (10 ** 36 / 2 / limMul(gamma)), BRACKET_FLOOR_DEN * WAD)
	limMul := LimMul(gamma)
	f := fp.Div(&wadSq, &two)
	f = fp.Div(&f, &limMul)
	f = fp.Mul(&bracketFloorNum, &f)
	den := fp.Mul(&bracketFloorDen, wad)
	return fp.FullMulDiv(d, &f, &den)
}

// SolvePositioning narrows a caller-supplied valid bracket to the x0 where get_p = targetP (Illinois regula
// falsi, every 4th step a bisection), to POSITIONING_TOL. The weight subtractions underflow on an invalid bracket.
//
// port of UniPoolPairEffectiveState.solvePositioning.
func SolvePositioning(steps *Steps, ann, gamma, d, targetP *uint256.Int, b Bracket) Bracket {
	b.FLo = fp.Sub(targetP, &b.PLo)
	b.FHi = fp.Sub(&b.PHi, targetP)
	b.Side = 0
	tol := fp.FullMulDiv(targetP, &positioningTolWad, wad)
	for i := 0; i < maxBisect; i++ {
		w := fp.Sub(&b.Hi, &b.Lo)
		if !w.Gt(&one) {
			break
		}
		illinoisStep(steps, ann, gamma, d, targetP, &b, i%4 == 3)
		pw := fp.Sub(&b.PHi, &b.PLo)
		if !pw.Gt(&tol) {
			break
		}
	}
	return b
}

// illinoisStep is one safeguarded falsi step: probe the secant (or the midpoint), replace the endpoint on its side.
//
// port of UniPoolPairEffectiveState._illinoisStep.
func illinoisStep(steps *Steps, ann, gamma, d, targetP *uint256.Int, b *Bracket, bisect bool) {
	var mid uint256.Int
	span := fp.Sub(&b.Hi, &b.Lo)
	if bisect || b.FLo.IsZero() || b.FHi.IsZero() {
		h := fp.Div(&span, &two)
		mid = fp.Add(&b.Lo, &h)
	} else {
		den := fp.Add(&b.FLo, &b.FHi)
		step := fp.FullMulDiv(&b.FLo, &span, &den)
		mid = fp.Add(&b.Lo, &step)
	}
	if !mid.Gt(&b.Lo) {
		mid = fp.Add(&b.Lo, &one)
	} else if !mid.Lt(&b.Hi) {
		mid = fp.Sub(&b.Hi, &one)
	}
	ySeed := interpY(b, &mid)
	if ySeed.IsZero() {
		ySeed = CardanoYSeed(ann, gamma, &mid, d)
	}
	yMid := GetYSeeded(steps, ann, gamma, &mid, d, &ySeed)
	pMid := GetP(ann, gamma, &mid, &yMid, d)
	if !pMid.Gt(targetP) {
		b.Lo = mid
		b.PLo = pMid
		b.FLo = fp.Sub(targetP, &pMid)
		b.YLo = yMid
		if b.Side == 1 {
			h := fp.Add(&b.FHi, &one)
			b.FHi = fp.Div(&h, &two)
		}
		b.Side = 1
	} else {
		b.Hi = mid
		b.PHi = pMid
		b.FHi = fp.Sub(&pMid, targetP)
		b.YHi = yMid
		if b.Side == 2 {
			h := fp.Add(&b.FLo, &one)
			b.FLo = fp.Div(&h, &two)
		}
		b.Side = 2
	}
}

// interpY is the probe's Newton seed, get_y(mid) interpolated from the endpoints' y; 0 (cold) when degenerate.
//
// port of UniPoolPairEffectiveState._interpY.
func interpY(b *Bracket, mid *uint256.Int) uint256.Int {
	if b.YLo.IsZero() || b.YHi.IsZero() || b.YLo.Lt(&b.YHi) {
		return zero
	}
	// yHi + (yLo - yHi).fullMulDiv(hi - mid, hi - lo)
	dy := fp.Sub(&b.YLo, &b.YHi)
	hm := fp.Sub(&b.Hi, mid)
	hl := fp.Sub(&b.Hi, &b.Lo)
	t := fp.FullMulDiv(&dy, &hm, &hl)
	return fp.Add(&b.YHi, &t)
}

// TryFastReconstruct is the tier-1 closed-probe fast solve, re-anchored canonically; ok == false is a miss (the
// caller falls back), never out-of-range. p is the anchored point's canonical get_p.
//
// port of UniPoolPairEffectiveState.tryFastReconstruct.
func TryFastReconstruct(steps *Steps, ann, gamma, d, targetP *uint256.Int, favorCredit bool, uWarm *uint256.Int) (ok bool, x0, x1, p uint256.Int) {
	if steps.memo == nil {
		return tryFastReconstruct(steps, ann, gamma, d, targetP, favorCredit, uWarm)
	}
	e, c := steps.lookup(memoFastReconstruct, ann, gamma, d, favorCredit, &[3]uint256.Int{*targetP, *uWarm})
	if e != nil {
		return e.ok, e.out[0], e.out[1], e.out[2]
	}
	ok, x0, x1, p = tryFastReconstruct(steps, ann, gamma, d, targetP, favorCredit, uWarm)
	steps.record(&c, ok, &x0, &x1, &p)
	return ok, x0, x1, p
}

// tryFastReconstruct is TryFastReconstruct's solve, which a Memo replays.
func tryFastReconstruct(steps *Steps, ann, gamma, d, targetP *uint256.Int, favorCredit bool, uWarm *uint256.Int) (ok bool, x0, x1, p uint256.Int) {
	found, xr := fastSolve(steps, ann, gamma, d, targetP, uWarm, &fastTolDiv)
	if !found {
		return false, zero, zero, zero
	}
	floor := BracketFloor(gamma, d)
	dl := fp.Div(d, &BracketLoDiv)
	lo := fp.Max(&dl, &floor)
	hi := fp.Mul(d, &BracketHiMul)
	if xr.Lt(&lo) || xr.Gt(&hi) {
		return false, zero, zero, zero
	}
	ok, x0, x1, p = anchorSide(steps, ann, gamma, d, targetP, favorCredit, &xr)
	if x1.Lt(&floor) {
		return false, zero, zero, zero
	}
	return ok, x0, x1, p
}

// anchorSide re-anchors a fast root canonically: x1 = get_y(x0), nudged (1e-9 of x0 per step) to the solvency
// side of the target.
//
// port of UniPoolPairEffectiveState._anchorSide.
func anchorSide(steps *Steps, ann, gamma, d, targetP *uint256.Int, favorCredit bool, x0In *uint256.Int) (bool, uint256.Int, uint256.Int, uint256.Int) {
	x0 := *x0In
	ySeed := CardanoYSeed(ann, gamma, &x0, d)
	for range fastNudgeCap {
		y, okY := TryGetYSeeded(steps, ann, gamma, &x0, d, &ySeed)
		if !okY {
			return false, zero, zero, zero
		}
		pC := GetP(ann, gamma, &x0, &y, d)
		if (favorCredit && !pC.Lt(targetP)) || (!favorCredit && !pC.Gt(targetP)) {
			return true, x0, y, pC
		}
		q := fp.Div(&x0, &billion)
		step := fp.Max(&q, &one)
		if favorCredit {
			x0 = fp.Add(&x0, &step)
		} else {
			x0 = fp.Sub(&x0, &step)
		}
		ySeed = y
	}
	return false, zero, zero, zero
}

// fastCtx is UniPoolPairEffectiveState.FastCtx.
type fastCtx struct {
	gamma, d, dSq4, nnag2, kw1, targetP, tolDiv uint256.Int

	steps *Steps // the caller's count of the points priced, not in the source
}

// fastPt is UniPoolPairEffectiveState.FastPt; h is an int256 word.
type fastPt struct {
	valid bool
	x0    uint256.Int
	h     uint256.Int
}

// fastSolveState is UniPoolPairEffectiveState.FastSolve; ha, hb are int256
// words.
type fastSolveState struct {
	ua, ha, ub, hb uint256.Int
	stickA, stickB uint256.Int
}

// fastSolve is the scalar root-find H(u) = x0(u)·x1(u) − u = 0: walk-down, geometric bracketing, Illinois regula
// falsi.
//
// port of UniPoolPairEffectiveState._fastSolve.
func fastSolve(steps *Steps, ann, gamma, d, targetP, uWarm, tolDiv *uint256.Int) (bool, uint256.Int) {
	if ann.Lt(MinA) || ann.Gt(MaxA) || gamma.Lt(MinGamma) || gamma.Gt(MaxGamma) || d.Lt(MinD) || d.Gt(MaxD) {
		return false, zero
	}
	gg := fp.Mul(gamma, gamma)
	c := fastCtx{
		steps:   steps,
		gamma:   *gamma,
		d:       *d,
		dSq4:    fp.FullMulDiv(d, d, &four),
		nnag2:   fp.FullMulDiv(ann, &gg, &aMul),
		targetP: *targetP,
		tolDiv:  *tolDiv,
	}
	gg2 := fp.Mul(gamma, gamma)
	c.kw1 = fp.FullMulDiv(ann, &gg2, &fourAMul)
	var w fastSolveState
	warmStart := func() uint256.Int {
		if uWarm.IsZero() || uWarm.Gt(&c.dSq4) {
			return fp.Div(&c.dSq4, &two)
		}
		return *uWarm
	}
	w.ua = warmStart()

	{
		var a fastPt
		q := fp.Div(&w.ua, &fortyNinetySix)
		step := fp.Max(&q, &one)
		for range fastWalkCap {
			a = fastPoint(&c, &w.ua)
			if a.valid {
				break
			}
			if w.ua.Gt(&step) {
				w.ua = fp.Sub(&w.ua, &step)
			} else {
				w.ua = one
			}
			step = fp.Mul(&step, &two)
		}
		if !a.valid {
			w.ua = warmStart()
			q = fp.Div(&w.ua, &fortyNinetySix)
			step = fp.Max(&q, &one)
			for range fastWalkRetryCap {
				a = fastPoint(&c, &w.ua)
				if a.valid || w.ua.Eq(&one) {
					break
				}
				if w.ua.Gt(&step) {
					w.ua = fp.Sub(&w.ua, &step)
				} else {
					w.ua = one
				}
				// step += step / 4 + 1
				s4 := fp.Div(&step, &four)
				s4 = fp.Add(&s4, &one)
				step = fp.Add(&step, &s4)
			}
			if !a.valid {
				return false, zero
			}
		}
		if a.h.IsZero() {
			return true, a.x0
		}
		w.ha = a.h
	}

	{
		q := fp.Div(&w.ua, &fiveTwelve)
		step := fp.Max(&q, &one)
		goUp := w.ha.Sign() > 0
		u := w.ua
		bracketed := false
		for range fastBracketCap + fastBackoffCap {
			last := u
			if goUp {
				us := fp.Add(&u, &step)
				if us.Gt(&c.dSq4) {
					u = c.dSq4
				} else {
					u = fp.Add(&u, &step)
				}
			} else {
				if u.Gt(&step) {
					u = fp.Sub(&u, &step)
				} else {
					u = one
				}
			}
			b := fastPoint(&c, &u)
			if !b.valid {
				if step.LtUint64(4) {
					return false, zero
				}
				u, step = last, fp.Div(&step, &four)
				continue
			}
			if b.h.IsZero() {
				return true, b.x0
			}
			if (b.h.Sign() < 0) != (w.ha.Sign() < 0) {
				w.ub, w.hb, bracketed = u, b.h, true
				break
			}
			step = fp.Mul(&step, &two)
			if (goUp && u.Eq(&c.dSq4)) || (!goUp && u.Eq(&one)) {
				break
			}
		}
		if !bracketed {
			return false, zero
		}
	}

	for range fastFalsiCap {
		um := falsi(&w)
		m := fastPoint(&c, &um)
		if !m.valid {
			return false, zero
		}
		if m.h.IsZero() {
			return true, m.x0
		}
		if (m.h.Sign() < 0) == (w.ha.Sign() < 0) {
			w.ua, w.ha = um, m.h
			w.stickA.Clear()
			w.stickB = fp.Add(&w.stickB, &one)
		} else {
			w.ub, w.hb = um, m.h
			w.stickB.Clear()
			w.stickA = fp.Add(&w.stickA, &one)
		}
		mx := fp.Max(&w.ua, &w.ub)
		mn := fp.Min(&w.ua, &w.ub)
		width := fp.Sub(&mx, &mn)
		ut := fp.Div(&um, &c.tolDiv)
		tol := fp.Max(&ut, &four)
		if !width.Gt(&tol) {
			return true, m.x0
		}
	}
	return false, zero
}

// falsi is the falsi step um = ua + |ha|·(ub − ua)/(|ha| + |hb|), the stalled endpoint's weight halved per
// retention (Illinois); the midpoint on degenerate weights.
//
// port of UniPoolPairEffectiveState._falsi.
func falsi(w *fastSolveState) uint256.Int {
	loB := fp.Min(&w.ua, &w.ub)
	hiB := fp.Max(&w.ua, &w.ub)
	absA := absInt(&w.ha)
	absB := absInt(&w.hb)
	if w.stickB.Gt(&one) && absB.Gt(&one) {
		sb := fp.Sub(&w.stickB, &one)
		sh := fp.Min(&sb, uint256.NewInt(200))
		absB.Rsh(&absB, uint(sh[0]))
	}
	if w.stickA.Gt(&one) && absA.Gt(&one) {
		sa := fp.Sub(&w.stickA, &one)
		sh := fp.Min(&sa, uint256.NewInt(200))
		absA.Rsh(&absA, uint(sh[0]))
	}
	den := fp.Add(&absA, &absB)
	if den.IsZero() {
		hl := fp.Sub(&hiB, &loB)
		hl = fp.Div(&hl, &two)
		return fp.Add(&loB, &hl)
	}
	var span uint256.Int
	if w.ua.Lt(&w.ub) {
		span = fp.Sub(&w.ub, &w.ua)
	} else {
		span = fp.Sub(&w.ua, &w.ub)
	}
	step := fp.FullMulDiv(&absA, &span, &den)
	var um uint256.Int
	if w.ua.Lt(&w.ub) {
		um = fp.Add(&w.ua, &step)
	} else {
		um = fp.Sub(&w.ua, &step)
	}
	if !um.Gt(&loB) || !um.Lt(&hiB) {
		hl := fp.Sub(&hiB, &loB)
		hl = fp.Div(&hl, &two)
		um = fp.Add(&loB, &hl)
	}
	return um
}

// absInt is `uint256(h < 0 ? -h : h)` with the checked negation.
func absInt(h *uint256.Int) uint256.Int {
	if h.Sign() < 0 {
		return fp.Neg(h)
	}
	return *h
}

// fastPoint is the target-price point at balance product u: on the invariant only when h == 0.
//
// port of UniPoolPairEffectiveState._fastPoint.
func fastPoint(c *fastCtx, u *uint256.Int) (r fastPt) {
	if u.IsZero() || u.Gt(&c.dSq4) {
		return r
	}
	// k36 = (4 * u).fullMulDiv(1e36, c.d) / c.d
	u4 := fp.Mul(&four, u)
	k36 := fp.FullMulDiv(&u4, &wadSq, &c.d)
	k36 = fp.Div(&k36, &c.d)
	if k36.IsZero() || k36.Gt(&wadSq) {
		return r
	}

	var gk0 uint256.Int
	{
		gw := fp.Add(&c.gamma, wad)
		k2 := fp.Mul(&two, &k36)
		cube := fp.FullMulDiv(&k2, &k36, &wadSq)
		cube = fp.FullMulDiv(&cube, &k36, &wadSq)
		sq := fp.FullMulDiv(&k36, &k36, &wadSq)
		tg := fp.Mul(&two, &c.gamma)
		tg = fp.Add(&tg, &threeWad)
		sq = fp.FullMulDiv(&sq, &tg, wad)
		gw2 := fp.Mul(&gw, &gw)
		add := fp.Add(&cube, &gw2)
		if !add.Gt(&sq) {
			return r
		}
		gk0 = fp.Sub(&add, &sq)
	}

	c.steps.Fast++ // the point is priced from here on: the guards above are cheap
	// m = nnag2.fullMulDiv(u, d).fullMulDiv(k36, 1e36)
	m := fp.FullMulDiv(&c.nnag2, u, &c.d)
	m = fp.FullMulDiv(&m, &k36, &wadSq)

	var s uint256.Int
	{
		k18 := fp.Div(&k36, wad)
		gw := fp.Add(&c.gamma, wad)
		var g1k0 uint256.Int
		if gw.Gt(&k18) {
			g1k0 = fp.Sub(&gw, &k18)
		} else {
			g1k0 = fp.Sub(&k18, &gw)
		}
		g1k0 = fp.Add(&g1k0, &one)
		gsq := fp.Mul(&g1k0, &g1k0)
		kwad := fp.FullMulDiv(&c.kw1, &k18, &gsq)
		if kwad.IsZero() {
			return r
		}
		// s = c.d + (c.dSq4 - u).fullMulDiv(WAD, kwad * c.d)
		du := fp.Sub(&c.dSq4, u)
		kd := fp.Mul(&kwad, &c.d)
		t := fp.FullMulDiv(&du, wad, &kd)
		s = fp.Add(&c.d, &t)
	}
	d5 := fp.Mul(&five, &c.d)
	if s.Gt(&d5) {
		return r
	}

	var x1 uint256.Int
	{
		mg := fp.FullMulDiv(&m, wad, &gk0)
		sw := fp.Mul(&s, wad)
		if !c.targetP.Lt(wad) {
			dp := fp.Sub(&c.targetP, wad)
			if !dp.IsZero() {
				lim := fp.Div(&fp.MaxUint256, &dp)
				if !mg.Lt(&lim) {
					return r
				}
			}
			term := fp.FullMulDiv(&mg, &dp, wad)
			if !term.Lt(&sw) {
				return r
			}
			num := fp.Sub(&sw, &term)
			den := fp.Add(wad, &c.targetP)
			x1 = fp.Div(&num, &den)
		} else {
			wp := fp.Sub(wad, &c.targetP)
			t := fp.FullMulDiv(&mg, &wp, wad)
			num := fp.Add(&sw, &t)
			den := fp.Add(wad, &c.targetP)
			x1 = fp.Div(&num, &den)
		}
	}
	if x1.IsZero() || !x1.Lt(&s) {
		return r
	}
	r.x0 = fp.Sub(&s, &x1)
	// h = int256(x0 * x1) - int256(u): the product is checked, the casts are not, the subtraction is
	prod := fp.Mul(&r.x0, &x1)
	r.h = fp.SSub(&prod, u)
	r.valid = true
	return r
}

// CanonicalPoint is the clamp side's lattice point j·q (q = max(D >> 28, 1)) next to the root: credit the least j
// priced >= the target, debt the greatest j priced <= it.
//
// port of UniPoolPairEffectiveState.canonicalPoint.
func CanonicalPoint(steps *Steps, ann, gamma, d, targetP *uint256.Int, favorCredit bool, xGuess *uint256.Int) (bool, uint256.Int, uint256.Int) {
	if steps.memo == nil {
		return canonicalPoint(steps, ann, gamma, d, targetP, favorCredit, xGuess)
	}
	e, c := steps.lookup(memoCanonicalPoint, ann, gamma, d, favorCredit, &[3]uint256.Int{*targetP, *xGuess})
	if e != nil {
		return e.ok, e.out[0], e.out[1]
	}
	ok, x0, x1 := canonicalPoint(steps, ann, gamma, d, targetP, favorCredit, xGuess)
	steps.record(&c, ok, &x0, &x1, nil)
	return ok, x0, x1
}

// canonicalPoint is CanonicalPoint's solve, which a Memo replays.
func canonicalPoint(steps *Steps, ann, gamma, d, targetP *uint256.Int, favorCredit bool, xGuess *uint256.Int) (bool, uint256.Int, uint256.Int) {
	var dq uint256.Int
	dq.Rsh(d, canonShift)
	l := lattice{ann: ann, gamma: gamma, d: d, targetP: targetP, favorCredit: favorCredit, q: fp.Max(&dq, &one)}
	dl := fp.Div(d, &BracketLoDiv)
	floor := BracketFloor(gamma, d)
	lo := fp.Max(&dl, &floor)
	l.jMin = fp.DivUp(&lo, &l.q)
	hi := fp.Mul(d, &BracketHiMul)
	l.jMax = fp.Div(&hi, &l.q)
	if l.jMin.Gt(&l.jMax) {
		return false, zero, zero
	}
	var j uint256.Int
	if favorCredit {
		j = fp.Div(xGuess, &l.q)
	} else {
		j = fp.DivUp(xGuess, &l.q)
	}
	if j.Lt(&l.jMin) {
		j = l.jMin
	}
	if j.Gt(&l.jMax) {
		j = l.jMax
	}
	on, y, priced := l.onSide(steps, &j)
	if !priced {
		return false, zero, zero
	}
	var good, bad, yGood uint256.Int
	step := one
	if on {
		good, yGood = j, y
		for {
			c := l.step(&good, &step, false)
			if c.Eq(&good) {
				return true, fp.Mul(&good, &l.q), yGood
			}
			on, y, priced = l.onSide(steps, &c)
			if !priced {
				return false, zero, zero
			}
			if !on {
				bad = c
				break
			}
			good, yGood = c, y
			step.Lsh(&step, 1)
		}
	} else {
		bad = j
		for {
			c := l.step(&bad, &step, true)
			if c.Eq(&bad) {
				return false, zero, zero
			}
			on, y, priced = l.onSide(steps, &c)
			if !priced {
				return false, zero, zero
			}
			if on {
				good, yGood = c, y
				break
			}
			bad = c
			step.Lsh(&step, 1)
		}
	}
	for {
		var gap uint256.Int
		if good.Gt(&bad) {
			gap = fp.Sub(&good, &bad)
		} else {
			gap = fp.Sub(&bad, &good)
		}
		if !gap.Gt(&one) {
			break
		}
		var mid uint256.Int
		h := fp.Div(&gap, &two)
		if good.Gt(&bad) {
			mid = fp.Add(&bad, &h)
		} else {
			mid = fp.Add(&good, &h)
		}
		on, y, priced = l.onSide(steps, &mid)
		if !priced {
			return false, zero, zero
		}
		if on {
			good, yGood = mid, y
		} else {
			bad = mid
		}
	}
	return true, fp.Mul(&good, &l.q), yGood
}

// TryFastCanonical is CanonicalPoint of the tier-1 fast root, in place of its anchor.
//
// port of UniPoolPairEffectiveState.tryFastCanonical.
func TryFastCanonical(steps *Steps, ann, gamma, d, targetP *uint256.Int, favorCredit bool, uWarm *uint256.Int) (bool, uint256.Int, uint256.Int) {
	if steps.memo == nil {
		return tryFastCanonical(steps, ann, gamma, d, targetP, favorCredit, uWarm)
	}
	e, c := steps.lookup(memoFastCanonical, ann, gamma, d, favorCredit, &[3]uint256.Int{*targetP, *uWarm})
	if e != nil {
		return e.ok, e.out[0], e.out[1]
	}
	ok, x0, x1 := tryFastCanonical(steps, ann, gamma, d, targetP, favorCredit, uWarm)
	steps.record(&c, ok, &x0, &x1, nil)
	return ok, x0, x1
}

// tryFastCanonical is TryFastCanonical's solve, which a Memo replays.
func tryFastCanonical(steps *Steps, ann, gamma, d, targetP *uint256.Int, favorCredit bool, uWarm *uint256.Int) (bool, uint256.Int, uint256.Int) {
	found, x0 := fastSolve(steps, ann, gamma, d, targetP, uWarm, &canonGuessTolDiv)
	if !found {
		return false, zero, zero
	}
	return CanonicalPoint(steps, ann, gamma, d, targetP, favorCredit, &x0)
}

// lattice is UniPoolPairEffectiveState.Lattice.
type lattice struct {
	ann, gamma, d, targetP *uint256.Int
	favorCredit            bool
	q, jMin, jMax          uint256.Int
}

// onSide reports whether lattice point j prices on the clamp side.
//
// port of UniPoolPairEffectiveState._onSide.
func (l *lattice) onSide(steps *Steps, j *uint256.Int) (on bool, y uint256.Int, priced bool) {
	x0 := fp.Mul(j, &l.q)
	var p uint256.Int
	p, y, priced = LatticePrice(steps, l.ann, l.gamma, l.d, &x0)
	if !priced {
		return false, y, false
	}
	if l.favorCredit {
		return !p.Lt(l.targetP), y, true
	}
	return !p.Gt(l.targetP), y, true
}

// LatticePrice is a lattice point's price get_p(x0, get_y(x0)), get_y polished from the Cardano seed.
//
// port of UniPoolPairEffectiveState._latticePrice.
func LatticePrice(steps *Steps, ann, gamma, d, x0 *uint256.Int) (p, y uint256.Int, priced bool) {
	y, priced = TryGetYAnalytic(steps, ann, gamma, x0, d)
	if priced {
		p = GetP(ann, gamma, x0, &y, d)
	}
	return p, y, priced
}

// step moves j by step lattice points onto (toClampSide) or off the clamp side, clamped to the lattice.
//
// port of UniPoolPairEffectiveState._latticeStep.
func (l *lattice) step(j, step *uint256.Int, toClampSide bool) uint256.Int {
	if l.favorCredit != toClampSide {
		lim := fp.Add(&l.jMin, step)
		if j.Gt(&lim) {
			return fp.Sub(j, step)
		}
		return l.jMin
	}
	js := fp.Add(j, step)
	if js.Lt(&l.jMax) {
		return fp.Add(j, step)
	}
	return l.jMax
}

// tryReconstruct is the canonical bisection: ok == false when targetP is not bracketed.
//
// port of UniPoolPairEffectiveState._tryReconstruct.
func tryReconstruct(steps *Steps, ann, gamma, d, targetP *uint256.Int, favorCredit bool) (bool, uint256.Int, uint256.Int) {
	lo, hi, pLo, pHi := CanonicalBracket(steps, ann, gamma, d)
	if targetP.Lt(&pLo) || targetP.Gt(&pHi) {
		return false, zero, zero
	}
	for i := 0; i < maxBisect; i++ {
		w := fp.Sub(&hi, &lo)
		if !w.Gt(&one) {
			break
		}
		h := fp.Div(&w, &two)
		mid := fp.Add(&lo, &h)
		pMid := priceAt(steps, ann, gamma, d, &mid)
		if !pMid.Gt(targetP) {
			lo = mid
			pLo = pMid
		} else {
			hi = mid
			pHi = pMid
		}
		pw := fp.Sub(&pHi, &pLo)
		tol := fp.FullMulDiv(targetP, &priceTolWad, wad)
		if !pw.Gt(&tol) {
			break
		}
	}
	x0 := lo
	if favorCredit {
		x0 = hi
	}
	x1 := GetY(steps, ann, gamma, &x0, d)
	return true, x0, x1
}

// priceAt is the canonical spot get_p at (x0, get_y(x0)) on the fixed-D curve.
//
// port of UniPoolPairEffectiveState._priceAt.
func priceAt(steps *Steps, ann, gamma, d, x0 *uint256.Int) uint256.Int {
	x1 := GetY(steps, ann, gamma, x0, d)
	return GetP(ann, gamma, x0, &x1, d)
}
