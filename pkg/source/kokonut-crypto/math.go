package kokonutcrypto

import (
	"errors"
	"fmt"
	"time"

	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Checked helpers: the contract's uint256 math reverts where these return an error.

// mulDiv sets z = a*b/d with a 512-bit product.
func mulDiv(z, a, b, d *uint256.Int) error {
	if d.IsZero() {
		return ErrDenominatorZero
	}
	if _, overflow := z.MulDivOverflow(a, b, d); overflow {
		return ErrOverflow
	}
	return nil
}

func mul(z, a, b *uint256.Int) error {
	if _, overflow := z.MulOverflow(a, b); overflow {
		return ErrOverflow
	}
	return nil
}

func sub(z, a, b *uint256.Int) error {
	if _, underflow := z.SubOverflow(a, b); underflow {
		return ErrOverflow
	}
	return nil
}

func absDiff(z, a, b *uint256.Int) *uint256.Int {
	if a.Gt(b) {
		return z.Sub(a, b)
	}
	return z.Sub(b, a)
}

func sortArray(a [2]uint256.Int) [2]uint256.Int {
	if a[0].Lt(&a[1]) {
		a[0], a[1] = a[1], a[0]
	}
	return a
}

func geometricMean(x [2]uint256.Int, sort bool) (*uint256.Int, error) {
	if sort {
		x = sortArray(x)
	}
	D := new(uint256.Int).Set(&x[0])
	var DPrev, diff, tmp uint256.Int
	for range 255 {
		DPrev.Set(D)
		if err := mulDiv(&tmp, &x[0], &x[1], D); err != nil {
			return nil, err
		}
		D.Add(D, &tmp)
		D.Rsh(D, 1)
		absDiff(&diff, D, &DPrev)
		if !diff.Gt(big256.U1) {
			return D, nil
		}
		if _, overflow := tmp.MulOverflow(&diff, big256.BONE); !overflow && tmp.Lt(D) {
			return D, nil
		}
	}
	return nil, ErrDidNotCoverage
}

func newtonD(mA, mGamma *uint256.Int, xUnsorted [2]uint256.Int) (*uint256.Int, error) {
	if mA.Lt(MinA) || mA.Gt(MaxA) {
		return nil, ErrUnsafeValuesA
	}
	if mGamma.Lt(MinGamma) || mGamma.Gt(MaxGamma) {
		return nil, ErrUnsafeValuesGamma
	}
	x := sortArray(xUnsorted)
	if x[0].Lt(big256.TenPow(9)) || x[0].Gt(big256.TenPow(33)) {
		return nil, ErrUnsafeValuesXi
	}
	var tmp uint256.Int
	if tmp.Mul(&x[1], big256.BONE).Lt(big256.TenPow(14)) {
		return nil, ErrUnsafeValuesXi
	}

	mean, err := geometricMean(x, false)
	if err != nil {
		return nil, err
	}
	var D, S, DPrev, K0, g1k0, mul1, mul2, negFprime, DPlus, DMinus, diff, frac uint256.Int
	D.Lsh(mean, 1)
	S.Add(&x[0], &x[1])
	gamma1 := new(uint256.Int).Add(mGamma, big256.BONE)

	for range 255 {
		DPrev.Set(&D)
		// K0 = 1e18 * N^2 * x0 / D * x1 / D
		if err = errors.Join(
			mulDiv(&K0, tmp.Mul(big256.BONE, big256.U4), &x[0], &D),
			mulDiv(&K0, &K0, &x[1], &D),
		); err != nil {
			return nil, err
		}

		absDiff(&g1k0, gamma1, &K0).AddUint64(&g1k0, 1)

		// mul1 = 1e18 * D / gamma * g1k0 / gamma * g1k0 * A_MULTIPLIER / A
		if err = errors.Join(
			mulDiv(&mul1, big256.BONE, &D, mGamma),
			mulDiv(&mul1, &mul1, &g1k0, mGamma),
			mul(&tmp, &mul1, &g1k0),
			mulDiv(&mul1, &tmp, AMultiplier, mA),
		); err != nil {
			return nil, err
		}
		// mul2 = 2 * 1e18 * N * K0 / g1k0
		if err = mulDiv(&mul2, tmp.Mul(big256.BONE, big256.U4), &K0, &g1k0); err != nil {
			return nil, err
		}
		// negFprime = (S + S*mul2/1e18 + mul1*N/K0) - mul2*D/1e18
		if err = mulDiv(&negFprime, &S, &mul2, big256.BONE); err != nil {
			return nil, err
		}
		negFprime.Add(&negFprime, &S)
		if err = mulDiv(&tmp, &mul1, big256.U2, &K0); err != nil {
			return nil, err
		}
		negFprime.Add(&negFprime, &tmp)
		if err = errors.Join(mulDiv(&tmp, &mul2, &D, big256.BONE), sub(&negFprime, &negFprime, &tmp)); err != nil {
			return nil, err
		}

		// D -= f / fprime
		tmp.Add(&negFprime, &S)
		if err = errors.Join(
			mulDiv(&DPlus, &D, &tmp, &negFprime),
			mulDiv(&DMinus, &D, &D, &negFprime),
		); err != nil {
			return nil, err
		}
		// DMinus +/- D * (mul1 / negFprime) / 1e18 * |1e18 - K0| / K0
		tmp.Div(&mul1, &negFprime)
		if err = errors.Join(
			mulDiv(&tmp, &D, &tmp, big256.BONE),
			mulDiv(&tmp, &tmp, absDiff(&frac, big256.BONE, &K0), &K0),
		); err != nil {
			return nil, err
		}
		if big256.BONE.Gt(&K0) {
			DMinus.Add(&DMinus, &tmp)
		} else if err = sub(&DMinus, &DMinus, &tmp); err != nil {
			return nil, err
		}
		if DPlus.Gt(&DMinus) {
			D.Sub(&DPlus, &DMinus)
		} else {
			D.Sub(&DMinus, &DPlus)
			D.Rsh(&D, 1)
		}

		absDiff(&diff, &D, &DPrev)
		limit := big256.TenPow(16)
		if D.Gt(limit) {
			limit = &D
		}
		if _, overflow := tmp.MulOverflow(&diff, big256.TenPow(14)); !overflow && tmp.Lt(limit) {
			for i := range x {
				if err = mulDiv(&frac, &x[i], big256.BONE, &D); err != nil {
					return nil, err
				}
				if frac.Lt(big256.TenPow(16)) || frac.Gt(big256.TenPow(20)) {
					return nil, ErrUnsafeValuesXi
				}
			}
			return &D, nil
		}
	}
	return nil, ErrDidNotCoverage
}

func newtonY(mA, mGamma, xj, D *uint256.Int) (*uint256.Int, error) {
	// Reference: https://github.com/curvefi/curve-crypto-contract/blob/master/contracts/two/CurveCryptoSwap2ETH.vy#L346-L349
	if mA.Lt(MinA) || mA.Gt(MaxA) {
		return nil, ErrUnsafeValuesA
	}
	if mGamma.Lt(MinGamma) || mGamma.Gt(MaxGamma) {
		return nil, ErrUnsafeValuesGamma
	}
	if D.Lt(big256.TenPow(17)) || D.Gt(big256.TenPow(33)) {
		return nil, ErrUnsafeValueD
	}

	var y, k0i, tmp uint256.Int
	if err := mul(&tmp, xj, big256.U4); err != nil {
		return nil, err
	}
	if tmp.IsZero() {
		return nil, ErrUnsafeValuesXi
	}
	y.Div(y.Mul(D, D), &tmp)
	if err := mulDiv(&k0i, tmp.Mul(big256.BONE, big256.U2), xj, D); err != nil {
		return nil, err
	}
	if k0i.Lt(tmp.Mul(big256.TenPow(16), big256.U2)) || k0i.Gt(tmp.Mul(big256.TenPow(20), big256.U2)) {
		return nil, ErrUnsafeValuesXi
	}

	var convergenceLimit uint256.Int
	convergenceLimit.Div(xj, big256.TenPow(14))
	if tmp.Div(D, big256.TenPow(14)).Gt(&convergenceLimit) {
		convergenceLimit.Set(&tmp)
	}
	if convergenceLimit.LtUint64(100) {
		convergenceLimit.SetUint64(100)
	}

	var K0, g1k0, mul1, mul2, s, yfprime, dyfprime, yPrev, fprime, yMinus, yPlus, diff, frac uint256.Int
	gamma1 := new(uint256.Int).Add(mGamma, big256.BONE)
	for range 255 {
		if err := mulDiv(&K0, tmp.Mul(&k0i, big256.U2), &y, D); err != nil {
			return nil, err
		}

		absDiff(&g1k0, gamma1, &K0).AddUint64(&g1k0, 1)

		// D / (A * N**N) * _g1k0**2 / gamma**2
		if err := errors.Join(
			mulDiv(&mul1, big256.BONE, D, mGamma),
			mulDiv(&mul1, &mul1, &g1k0, mGamma),
			mul(&tmp, &g1k0, AMultiplier),
			mulDiv(&mul1, &mul1, &tmp, mA),
			// 2*K0 / _g1k0
			mulDiv(&mul2, tmp.Mul(big256.BONE, big256.U2), &K0, &g1k0),
		); err != nil {
			return nil, err
		}
		mul2.Add(&mul2, big256.BONE)

		s.Add(xj, &y)
		if err := errors.Join(
			mul(&yfprime, big256.BONE, &y),
			mul(&tmp, &s, &mul2),
			mul(&dyfprime, D, &mul2),
		); err != nil {
			return nil, err
		}
		yfprime.Add(&yfprime, &tmp)
		yfprime.Add(&yfprime, &mul1)
		yPrev.Set(&y)

		if yfprime.Lt(&dyfprime) {
			y.Rsh(&yPrev, 1)
			continue
		}
		yfprime.Sub(&yfprime, &dyfprime)

		if y.IsZero() {
			return nil, ErrDenominatorZero
		}
		fprime.Div(&yfprime, &y)
		if fprime.IsZero() {
			return nil, ErrDenominatorZero
		}

		yMinus.Div(&mul1, &fprime)
		yPlus.Mul(big256.BONE, D)
		yPlus.Add(&yPlus, &yfprime)
		yPlus.Div(&yPlus, &fprime)
		if err := mulDiv(&tmp, &yMinus, big256.BONE, &K0); err != nil {
			return nil, err
		}
		yPlus.Add(&yPlus, &tmp)
		if err := mulDiv(&tmp, big256.BONE, &s, &fprime); err != nil {
			return nil, err
		}
		yMinus.Add(&yMinus, &tmp)
		if yPlus.Lt(&yMinus) {
			y.Rsh(&yPrev, 1)
		} else {
			y.Sub(&yPlus, &yMinus)
		}

		absDiff(&diff, &y, &yPrev)
		limit := tmp.Div(&y, big256.TenPow(14))
		if convergenceLimit.Gt(limit) {
			limit = &convergenceLimit
		}
		if diff.Lt(limit) {
			if err := mulDiv(&frac, &y, big256.BONE, D); err != nil {
				return nil, err
			}
			if frac.Lt(big256.TenPow(16)) || frac.Gt(big256.TenPow(20)) {
				return nil, ErrUnsafeValueY
			}
			return &y, nil
		}
	}
	return nil, ErrDidNotCoverage
}

func halfpow(power, precision *uint256.Int) (*uint256.Int, error) {
	var intpow, otherpow uint256.Int
	intpow.DivMod(power, big256.BONE, &otherpow)
	if intpow.GtUint64(59) {
		return new(uint256.Int), nil
	}
	result := new(uint256.Int).Rsh(big256.BONE, uint(intpow.Uint64()))
	if otherpow.IsZero() {
		return result, nil
	}
	var term, S, K, c uint256.Int
	term.Set(big256.BONE)
	S.Set(big256.BONE)
	x := new(uint256.Int).Mul(big256.U5, big256.TenPow(17))
	neg := false
	for i := 1; i < 256; i++ {
		K.Mul(K.SetUint64(uint64(i)), big256.BONE)
		c.Sub(&K, big256.BONE)
		if otherpow.Gt(&c) {
			c.Sub(&otherpow, &c)
			neg = !neg
		} else {
			c.Sub(&c, &otherpow)
		}
		c.Div(c.Mul(&c, x), big256.BONE)
		if err := mulDiv(&term, &term, &c, &K); err != nil {
			return nil, err
		}
		if !neg {
			S.Add(&S, &term)
		} else if err := sub(&S, &S, &term); err != nil {
			return nil, err
		}
		if term.Lt(precision) {
			if err := mulDiv(result, result, &S, big256.BONE); err != nil {
				return nil, err
			}
			return result, nil
		}
	}
	return nil, errors.New("did not converge")
}

func (t *PoolSimulator) getPrice(i int, mA, mGamma *uint256.Int, xp [2]uint256.Int, d *uint256.Int) (*uint256.Int, error) {
	var k0, g1k0, k, sum, mulSum, tmp, dxi, dxj uint256.Int
	if err := errors.Join(
		mulDiv(&k0, tmp.Mul(big256.BONE, big256.U4), &xp[0], d),
		mulDiv(&k0, &k0, &xp[1], d),
	); err != nil {
		return nil, err
	}
	if k0.Gt(big256.BONE) {
		return nil, ErrK0
	}
	g1k0.Sub(tmp.Add(mGamma, big256.BONE), &k0)

	if err := errors.Join(
		mul(&tmp, &k0, mGamma),
		mulDiv(&k, mA, &tmp, &g1k0),
		mulDiv(&k, &k, mGamma, &g1k0),
	); err != nil {
		return nil, err
	}
	k.Div(&k, AMultiplier)
	k.Rsh(&k, 2)

	sum.Add(&xp[0], &xp[1])
	if d.Gt(&sum) {
		return nil, ErrD
	}

	// mulSum = (s-d) * (gamma + 1e18 + k0) / g1k0 + d*k0/k/N^2
	tmp.Add(big256.BONE, &k0)
	tmp.Add(&tmp, mGamma)
	if err := errors.Join(
		mulDiv(&mulSum, sum.Sub(&sum, d), &tmp, &g1k0),
		mulDiv(&tmp, d, &k0, &k),
	); err != nil {
		return nil, err
	}
	mulSum.Add(&mulSum, tmp.Rsh(&tmp, 2))

	j := 1 - i
	if err := errors.Join(
		mulDiv(&dxi, PrecisionPriceScale, &mulSum, &xp[j]),
		mulDiv(&dxj, PrecisionPriceScale, &mulSum, &xp[i]),
	); err != nil {
		return nil, err
	}
	dxi.Add(&dxi, PrecisionPriceScale)
	dxj.Add(&dxj, PrecisionPriceScale)

	res := new(uint256.Int)
	if err := mulDiv(res, PrecisionPriceScale, &dxj, &dxi); err != nil {
		return nil, err
	}
	num, den := PrecisionPriceScale, t.PriceScale
	if i != 0 {
		num, den = t.PriceScale, PrecisionPriceScale
	}
	if err := mulDiv(res, res, num, den); err != nil {
		return nil, err
	}
	return res, nil
}

func (t *PoolSimulator) aGamma() (*uint256.Int, *uint256.Int, error) {
	t1 := t.FutureAGammaTime
	mA, mGamma := t.FutureA, t.FutureGamma

	var now = time.Now().Unix()
	if now < t1 {
		// handle ramping up and down of A
		t0 := t.InitialAGammaTime

		// Less readable but more compact way of writing and converting to uint256
		// gamma0: uint256 = bitwise_and(AGamma0, 2**128-1)
		// A0: uint256 = shift(AGamma0, -128)
		// A1 = A0 + (A1 - A0) * (block.timestamp - t0) / (t1 - t0)
		// gamma1 = gamma0 + (gamma1 - gamma0) * (block.timestamp - t0) / (t1 - t0)
		t1 -= t0
		t0 = now - t0
		t2 := t1 - t0
		if t0 < 0 || t1 <= 0 { // the chain's uint256 subtraction reverts before the ramp starts
			return nil, nil, ErrOverflow
		}

		ramp := func(from, to *uint256.Int) *uint256.Int {
			var a, b uint256.Int
			a.Mul(from, a.SetUint64(uint64(t2)))
			a.Add(&a, b.Mul(to, b.SetUint64(uint64(t0))))
			return new(uint256.Int).Div(&a, b.SetUint64(uint64(t1)))
		}
		mA, mGamma = ramp(t.InitialA, mA), ramp(t.InitialGamma, mGamma)
	}

	return mA, mGamma, nil
}

func (t *PoolSimulator) feeRate(xp [2]uint256.Int) (*uint256.Int, error) {
	var sum, inner, f, den, tmp, res uint256.Int
	sum.Add(&xp[0], &xp[1])
	if err := errors.Join(
		mulDiv(&inner, tmp.Mul(big256.BONE, big256.U4), &xp[0], &sum),
		mulDiv(&inner, &inner, &xp[1], &sum),
		sub(&den, den.Add(t.FeeGamma, big256.BONE), &inner),
		mulDiv(&f, t.FeeGamma, big256.BONE, &den),
	); err != nil {
		return nil, err
	}
	if err := errors.Join(
		sub(&tmp, big256.BONE, &f),
		mul(&tmp, t.OutFee, &tmp),
		mul(&res, t.MidFee, &f),
	); err != nil {
		return nil, err
	}
	res.Add(&res, &tmp)
	return new(uint256.Int).Div(&res, big256.BONE), nil
}

// GetDy https://basescan.org/address/0x73c3a78e5ff0d216a50b11d51b262ca839fcfe17#code
func (t *PoolSimulator) GetDy(i int, j int, dx *uint256.Int) (*uint256.Int, *uint256.Int, error) {
	if i+j != 1 {
		return nil, nil, fmt.Errorf("tokenIn and tokenOut are not valid")
	}

	mA, mGamma, err := t.aGamma()
	if err != nil {
		return nil, nil, err
	}

	xp := [2]uint256.Int{t.Info.Reserves[0], t.Info.Reserves[1]} // xp: uint256[N_COINS] = self.balances

	d0 := t.D
	if t.FutureAGammaTime > 0 {
		std, err := t.standardize(&xp[0], &xp[1])
		if err != nil {
			return nil, nil, err
		}
		if d0, err = newtonD(mA, mGamma, std); err != nil {
			return nil, nil, err
		}
	}

	if _, overflow := xp[i].AddOverflow(&xp[i], dx); overflow {
		return nil, nil, ErrOverflow
	}
	if xp, err = t.standardize(&xp[0], &xp[1]); err != nil {
		return nil, nil, err
	}

	y, err := newtonY(mA, mGamma, &xp[i], d0)
	if err != nil {
		return nil, nil, err
	}
	if !xp[j].Gt(y) {
		return nil, nil, ErrDySmallerThanZero
	}
	dy := new(uint256.Int).Sub(&xp[j], y)

	xp[j].Sub(&xp[j], dy)
	if dy, err = t.unStandardize(dy.SubUint64(dy, 1), j); err != nil {
		return nil, nil, err
	}
	dyFee, err := t.feeRate(xp)
	if err != nil {
		return nil, nil, err
	}
	if err = mulDiv(dyFee, dyFee, dy, PrecisionFee); err != nil {
		return nil, nil, err
	}
	if err = sub(dy, dy, dyFee); err != nil {
		return nil, nil, err
	}

	return dy, dyFee, nil
}

func (t *PoolSimulator) Exchange(i int, j int, dx *uint256.Int) (*uint256.Int, error) {
	if i+j != 1 {
		return nil, ErrIndexOutOfRange
	}
	if dx.IsZero() {
		return nil, errors.New("do not exchange 0 coins")
	}

	mA, mGamma, err := t.aGamma()
	if err != nil {
		return nil, err
	}
	if t.FutureAGammaTime > 0 {
		std, err := t.standardize(&t.Info.Reserves[0], &t.Info.Reserves[1])
		if err != nil {
			return nil, err
		}
		if t.D, err = newtonD(mA, mGamma, std); err != nil {
			return nil, err
		}
		now := time.Now().Unix()
		if now >= t.FutureAGammaTime {
			t.FutureAGammaTime = 1
		}
	}

	xp1 := [2]uint256.Int{t.Info.Reserves[0], t.Info.Reserves[1]} // xp: uint256[N_COINS] = self.balances
	if _, overflow := xp1[i].AddOverflow(&xp1[i], dx); overflow {
		return nil, ErrOverflow
	}
	t.Info.Reserves[i] = xp1[i]
	if xp1, err = t.standardize(&xp1[0], &xp1[1]); err != nil {
		return nil, err
	}

	y, err := newtonY(mA, mGamma, &xp1[i], t.D)
	if err != nil {
		return nil, err
	}
	if !xp1[j].Gt(y) {
		return nil, ErrDySmallerThanZero
	}
	dy := new(uint256.Int).Sub(&xp1[j], y)

	xp1[j].Sub(&xp1[j], dy)
	if dy, err = t.unStandardize(dy.SubUint64(dy, 1), j); err != nil {
		return nil, err
	}
	dyFee, err := t.feeRate(xp1)
	if err != nil {
		return nil, err
	}
	if err = mulDiv(dyFee, dyFee, dy, PrecisionFee); err != nil {
		return nil, err
	}
	if err = errors.Join(sub(dy, dy, dyFee), sub(&t.Info.Reserves[j], &t.Info.Reserves[j], dy)); err != nil {
		return nil, err
	}

	if xp1, err = t.standardize(&t.Info.Reserves[0], &t.Info.Reserves[1]); err != nil {
		return nil, err
	}
	if err = t.tweakPrice(mA, mGamma, xp1); err != nil {
		return nil, err
	}

	return dy, nil
}

func (t *PoolSimulator) tweakPrice(mA, mGamma *uint256.Int, xp [2]uint256.Int) error {
	oldPriceScale := t.PriceScale
	newPriceOracle := t.PriceOracle

	lastPricesTimestamp := t.LastPricesTimestamp
	blockTimestamp := time.Now().Unix()
	if lastPricesTimestamp < blockTimestamp {
		var elapsed, tmp, price uint256.Int
		if err := mulDiv(&elapsed, elapsed.SetUint64(uint64(blockTimestamp-lastPricesTimestamp)), big256.BONE,
			t.MaHalfTime); err != nil {
			return err
		}
		alpha, err := halfpow(&elapsed, big256.TenPow(10))
		if err != nil {
			return err
		}
		// price = max(min(lastPrices, 2*priceScale), priceScale/2)
		tmp.Lsh(oldPriceScale, 1)
		if tmp.Gt(t.LastPrices) {
			tmp.Set(t.LastPrices)
		}
		price.Rsh(oldPriceScale, 1)
		if price.Lt(&tmp) {
			price.Set(&tmp)
		}
		var oracleTerm uint256.Int
		if err = errors.Join(
			sub(&tmp, big256.BONE, alpha),
			mul(&tmp, &price, &tmp),
			mul(&oracleTerm, newPriceOracle, alpha),
		); err != nil {
			return err
		}
		tmp.Add(&tmp, &oracleTerm)
		newPriceOracle = new(uint256.Int).Div(&tmp, big256.BONE)
		t.PriceOracle = newPriceOracle
		t.LastPricesTimestamp = blockTimestamp
	}

	newD, err := newtonD(mA, mGamma, xp)
	if err != nil {
		return err
	}
	if t.LastPrices, err = t.getPrice(1, mA, mGamma, xp, newD); err != nil {
		return err
	}
	oldVirtualPrice := t.VirtualPrice

	// Update profit numbers without price adjustment first
	var mXp [2]uint256.Int
	var tmp uint256.Int
	mXp[0].Rsh(newD, 1)
	if err = mulDiv(&mXp[1], newD, PrecisionPriceScale, tmp.Lsh(oldPriceScale, 1)); err != nil {
		return err
	}
	newXcpProfit := big256.BONE
	newVirtualPrice := big256.BONE
	lpTotalSupply := t.LpSupply

	if !oldVirtualPrice.IsZero() {
		tmpGeo, err := geometricMean(mXp, true)
		if err != nil {
			return err
		}
		newVirtualPrice = new(uint256.Int)
		if err = mulDiv(newVirtualPrice, big256.BONE, tmpGeo, lpTotalSupply); err != nil {
			return err
		}
		newXcpProfit = new(uint256.Int)
		if err = mulDiv(newXcpProfit, t.XcpProfit, newVirtualPrice, oldVirtualPrice); err != nil {
			return err
		}

		tTmp := t.FutureAGammaTime
		if newVirtualPrice.Lt(oldVirtualPrice) && tTmp == 0 {
			return ErrLoss
		}
		if tTmp == 1 {
			t.FutureAGammaTime = 0
		}
	}

	t.XcpProfit = newXcpProfit
	var norm uint256.Int
	if err = mulDiv(&norm, newPriceOracle, big256.BONE, oldPriceScale); err != nil {
		return err
	}
	absDiff(&norm, &norm, big256.BONE)
	mAdjustmentStep := new(uint256.Int).Div(&norm, big256.U5)
	if mAdjustmentStep.Lt(t.AdjustmentStep) {
		mAdjustmentStep.Set(t.AdjustmentStep)
	}

	// (xcpProfit - 1e18) * ratio / 1e10 and virtualPrice - 1e18 are signed (two's complement), floored.
	var profitShare, gain, threshold uint256.Int
	if !newXcpProfit.Lt(big256.BONE) {
		err = mulDiv(&profitShare, tmp.Sub(newXcpProfit, big256.BONE), t.MinRemainingPostRebalanceRatio,
			PrecisionFee)
	} else {
		if _, overflow := profitShare.MulDivOverflow(tmp.Sub(big256.BONE, newXcpProfit),
			t.MinRemainingPostRebalanceRatio, PrecisionFee); overflow {
			err = ErrOverflow
		} else if !new(uint256.Int).MulMod(&tmp, t.MinRemainingPostRebalanceRatio, PrecisionFee).IsZero() {
			profitShare.AddUint64(&profitShare, 1)
		}
		profitShare.Neg(&profitShare)
	}
	if err != nil {
		return err
	}
	gain.Sub(newVirtualPrice, big256.BONE)
	threshold.Add(&profitShare, t.AllowedExtraProfit)

	needsAdjustment := t.NotAdjusted
	if !needsAdjustment && gain.Sgt(&threshold) && norm.Gt(mAdjustmentStep) && !oldVirtualPrice.IsZero() {
		needsAdjustment = true
		t.NotAdjusted = true
	}

	if needsAdjustment {
		if norm.Gt(mAdjustmentStep) && !oldVirtualPrice.IsZero() {
			// We reuse lastPrices_ as pNew
			pNew := new(uint256.Int)
			var stepTerm uint256.Int
			if err = errors.Join(
				mul(pNew, oldPriceScale, tmp.Sub(&norm, mAdjustmentStep)),
				mul(&stepTerm, mAdjustmentStep, newPriceOracle),
			); err != nil {
				return err
			}
			pNew.Div(pNew.Add(pNew, &stepTerm), &norm)

			// Calculate balances*prices
			mXp[0] = xp[0]
			if err = mulDiv(&mXp[1], &xp[1], pNew, oldPriceScale); err != nil {
				return err
			}

			// Calculate "extended bignumber product" invariant xCP and virtual price
			tmpD, err := newtonD(mA, mGamma, mXp)
			if err != nil {
				return err
			}
			mXp[0].Rsh(tmpD, 1)
			if err = mulDiv(&mXp[1], tmpD, PrecisionPriceScale, tmp.Lsh(pNew, 1)); err != nil {
				return err
			}

			// We reuse oldVirtualPrice here but it's not old anymore
			tmpGeo, err := geometricMean(mXp, true)
			if err != nil {
				return err
			}
			vp := new(uint256.Int)
			if err = mulDiv(vp, big256.BONE, tmpGeo, lpTotalSupply); err != nil {
				return err
			}

			// Proceed if we've got enough profit
			// if (oldVirtualPrice > 10**18) and (oldVirtualPrice - 10**18 > (xcpProfit - 10**18) * minRemainingPostRebalanceRatio):
			if vp.Gt(big256.BONE) && gain.Sub(vp, big256.BONE).Sgt(&profitShare) {
				t.PriceScale = pNew
				t.D = tmpD
				t.VirtualPrice = vp
			} else {
				t.NotAdjusted = false
				t.D = newD
				t.VirtualPrice = newVirtualPrice
			}
			return nil
		}
	}

	t.D = newD
	t.VirtualPrice = newVirtualPrice
	if needsAdjustment {
		t.NotAdjusted = false
	}

	return nil
}

func (t *PoolSimulator) standardize(x, y *uint256.Int) ([2]uint256.Int, error) {
	var result [2]uint256.Int
	var scale uint256.Int
	err := errors.Join(
		mul(&result[0], x, t.Precisions[0]),
		mul(&scale, t.Precisions[1], t.PriceScale),
		mulDiv(&result[1], y, &scale, PrecisionPriceScale),
	)
	return result, err
}

func (t *PoolSimulator) unStandardize(amount *uint256.Int, i int) (*uint256.Int, error) {
	res := new(uint256.Int)
	if i == 0 {
		if t.Precisions[0].IsZero() {
			return nil, ErrDenominatorZero
		}
		return res.Div(amount, t.Precisions[0]), nil
	}

	if err := mulDiv(res, amount, PrecisionPriceScale, t.Precisions[1]); err != nil {
		return nil, err
	}
	if t.PriceScale.IsZero() {
		return nil, ErrDenominatorZero
	}
	return res.Div(res, t.PriceScale), nil
}
