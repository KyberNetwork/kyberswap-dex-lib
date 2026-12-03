package curve

import (
	"github.com/holiman/uint256"

	fp "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/fixedpoint"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/revert"
)

// The stored-D reuse of CryptoSwapMath: a checkpoint of D is served when a staged residual of
// the invariant brackets it inside Newton's own window, so a swap's answer depends on the checkpoint it finds.

// TryGetDVerified is TryGetD served from dCandidate when DWithin accepts it inside the root window
// (dCandidate >> 60) + 16; any other candidate solves cold. Same verdict, same failure surface.
//
// port of CryptoSwapMath._tryGetDVerified.
func TryGetDVerified(ann, gamma, x0, x1, dCandidate *uint256.Int) (uint256.Int, bool) {
	if !dCandidate.IsZero() {
		checkParams(ann, gamma)
		hi, lo := sortDesc(x0, x1)
		if hi.Lt(MinX) || hi.Gt(MaxX) {
			revert.Throw(revert.ErrCryptoSwapInvalidInput)
		}
		if belowRatio(hi, lo) {
			return zero, false
		}
		// slack = (dCandidate >> ROOT_WINDOW_SHIFT) + ROOT_WINDOW_WEI
		var slack uint256.Int
		slack.Rsh(dCandidate, rootWindowShift)
		slack = fp.AddU(&slack, rootWindowWei)
		if DWithin(ann, gamma, hi, lo, dCandidate, &slack, &slack) {
			return classifyD(gamma, hi, lo, dCandidate)
		}
	}
	return TryGetD(ann, gamma, x0, x1)
}

// DWithin reports whether d lies in [D* − below, D* + above] around the exact invariant D* of (x0, x1), on the
// one-sided staged residual: an accepted d always does; a true one may still be refused.
//
// port of CryptoSwapMath._dWithin.
func DWithin(ann, gamma, x0, x1, d, below, above *uint256.Int) bool {
	// if (d <= above || d + below >= 1 << 128 || x0 > MAX_X || x1 > MAX_X || x0 == 0 || x1 == 0) return false
	if !d.Gt(above) {
		return false
	}
	dPlus := fp.Add(d, below)
	if !dPlus.Lt(&twoPow128) || x0.Gt(MaxX) || x1.Gt(MaxX) || x0.IsZero() || x1.IsZero() {
		return false
	}
	sum := fp.Add(x0, x1)
	k := RootK(&sum)
	// within_ = H⁺(d + below) <= 0 && H⁻(d − above) >= 0
	dHi := fp.Add(d, below)
	rHi := RootResidual(ann, gamma, x0, x1, &dHi, true, k)
	if rHi.Sign() > 0 {
		return false
	}
	dLo := fp.Sub(d, above)
	rLo := RootResidual(ann, gamma, x0, x1, &dLo, false, k)
	return rLo.Sign() >= 0
}

// YWithin reports whether y lies in [y* − below, y* + above] around the exact solved balance y* at (x, d),
// inside TryGetY's domain gates: an accepted y always does; a true one may still be refused.
//
// port of CryptoSwapMath._yWithin.
func YWithin(ann, gamma, x, d, y, below, above *uint256.Int) bool {
	if ann.Lt(MinA) || ann.Gt(MaxA) || gamma.Lt(MinGamma) || gamma.Gt(MaxGamma) {
		return false
	}
	// if (d < MIN_D || d > MAX_D || y <= above || y + below > d << 6) return false
	if d.Lt(MinD) || d.Gt(MaxD) || !y.Gt(above) {
		return false
	}
	yPlus := fp.Add(y, below)
	var d64 uint256.Int
	d64.Lsh(d, 6)
	if yPlus.Gt(&d64) {
		return false
	}
	limMul := LimMul(gamma)
	k0i := fp.FullMulDiv(&twoWad, x, d)
	if k0iOut(&k0i, &limMul) {
		return false
	}
	k := RootK(&d64)
	// within_ = H⁻(y + below) >= 0 && H⁺(y − above) <= 0
	yHi := fp.Add(y, below)
	rHi := RootResidual(ann, gamma, x, &yHi, d, false, k)
	if rHi.Sign() < 0 {
		return false
	}
	yLo := fp.Sub(y, above)
	rLo := RootResidual(ann, gamma, x, &yLo, d, true, k)
	return rLo.Sign() <= 0
}

// RootK is the staging exponent of RootResidual for balances bounded by bound: 253 − log2(bound), capped at 195.
//
// port of CryptoSwapMath._rootK.
func RootK(bound *uint256.Int) uint64 {
	l := fp.Log2(bound)
	if l > 253 {
		// 253 - log2(bound) underflows: the checked subtraction's panic
		revert.Throw(revert.Panic(revert.PanicOverflow))
	}
	k := 253 - l
	if k > rootKMax {
		k = rootKMax
	}
	return k
}

// shlW is the EVM's shl(n, x): 0 once n reaches 256.
func shlW(n uint64, x *uint256.Int) (z uint256.Int) {
	if n < 256 {
		z.Lsh(x, uint(n))
	}
	return z
}

// shrW is the EVM's shr(n, x): 0 once n reaches 256.
func shrW(n uint64, x *uint256.Int) (z uint256.Int) {
	if n < 256 {
		z.Rsh(x, uint(n))
	}
	return z
}

// bit is a bool as the EVM's 0/1 word.
func bit(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}

// stagedShr is the assembly's `add(or(shl(sub(256, k), hi), shr(k, lo)), and(up, iszero(iszero(and(lo, sub(one,
// 1))))))`: the 512-bit [hi lo] shifted right by k, plus one when rounding up and a shifted-out bit was set.
func stagedShr(hi, lo *uint256.Int, k uint64, one *uint256.Int, up uint64) uint256.Int {
	// sub(256, k) wraps for k > 256, and any shift of 256 or more is zero
	var a uint256.Int
	if k <= 256 {
		a = shlW(256-k, hi)
	}
	b := shrW(k, lo)
	a.Or(&a, &b)
	var m uint256.Int
	m.SubUint64(one, 1)
	m.And(lo, &m)
	a.AddUint64(&a, up&bit(!m.IsZero()))
	return a
}

// divUpW is the assembly's `add(div(a, b), and(up, iszero(iszero(mod(a, b)))))` (EVM div and mod: 0 by zero).
func divUpW(a, b *uint256.Int, up uint64) (z uint256.Int) {
	var r uint256.Int
	z.Div(a, b)
	r.Mod(a, b)
	z.AddUint64(&z, up&bit(!r.IsZero()))
	return z
}

// RootResidual is the normalised invariant residual H = 16·A·p·(σ − 1) − v·(1 + v/γ)² (p = x0·x1/D², σ = S/D,
// v = 1 − 4p), the sign of Curve's F, staged at 2^k with every rounding toward up: decreasing in d, increasing in
// each balance, ±2^250 outside the bracket. An int256 word.
//
// port of CryptoSwapMath._rootResidual, its assembly word for word (every operation
// wraps; shifts of 256 or more are zero; div and mod by zero are zero).
func RootResidual(ann, gamma, x0, x1, d *uint256.Int, upIn bool, k uint64) uint256.Int {
	up := bit(upIn)
	{
		var s uint256.Int
		s.Add(x0, x1)
		// past S: H < 0
		if d.Gt(&s) {
			return negTwoPow250
		}
		var p4, d2 uint256.Int
		p4.Mul(x0, x1)
		p4.Mul(&four, &p4)
		d2.Mul(d, d)
		// at or under 2√P: H >= 0, zero only at the balanced root D = S = 2√P
		if !d2.Gt(&p4) {
			if d2.Eq(&p4) && d.Eq(&s) {
				return zero
			}
			return twoPow250
		}
		// at S: H < 0
		if d.Eq(&s) {
			return negTwoPow250
		}
	}
	oneK := shlW(k, &one)
	// u_i = x_i·2^k / D, rounded toward up
	u0 := shlW(k, x0)
	u0 = divUpW(&u0, d, up)
	u1 := shlW(k, x1)
	u1 = divUpW(&u1, d, up)
	// p = u0·u1 / 2^k from the 512-bit product, toward up
	hi, lo := fp.FullMul(&u0, &u1)
	p := stagedShr(&hi, &lo, k, &oneK, up)
	// σ − 1, floored at 0: u0 := mul(gt(u0 + u1, one), sub(u0 + u1, one))
	u0.Add(&u0, &u1)
	if u0.Gt(&oneK) {
		u0.Sub(&u0, &oneK)
	} else {
		u0.Clear()
	}
	// T1 = (p·(σ − 1)/2^k)·4·ann / A_MULTIPLIER, toward up
	hi, lo = fp.FullMul(&p, &u0)
	t := stagedShr(&hi, &lo, k, &oneK, up)
	var ann4 uint256.Int
	ann4.Lsh(ann, 2)
	u1.Mul(&t, &ann4)
	t1 := divUpW(&u1, &aMul, up)
	// v = 1 − 4p on the SAME p, floored at 0
	p.Lsh(&p, 2)
	if oneK.Gt(&p) {
		u0.Sub(&oneK, &p)
	} else {
		u0.Clear()
	}
	// T2 = (v·rr/2^k)·rr/2^k with rr = 2^k + v·WAD/gamma, rounded AGAINST up
	up ^= 1
	u1.Mul(&u0, wad)
	u1 = divUpW(&u1, gamma, up)
	u1.Add(&oneK, &u1)
	hi, lo = fp.FullMul(&u0, &u1)
	u0 = stagedShr(&hi, &lo, k, &oneK, up)
	hi, lo = fp.FullMul(&u0, &u1)
	u0 = stagedShr(&hi, &lo, k, &oneK, up)
	var r uint256.Int
	r.Sub(&t1, &u0)
	return r
}
