package poe

import (
	"github.com/holiman/uint256"

	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Scales matching the on-chain contracts (see native.md): price is tokenY per
// tokenX scaled 1e24, alpha (concentration) is BPS (10000 = 1.0x), fee is HBPS
// (1e6 = 100%).
var (
	precision = u256.TenPow(24)
	bps       = u256.UBasisPoint
	hbps      = uint256.NewInt(1_000_000)
)

// quote is the result of getQuote: the net output, the actual (possibly
// partial) input consumed, and the fee — always denominated in tokenY,
// charged off the input on Y->X and off the output on X->Y.
type quote struct {
	amountOut *uint256.Int
	actualIn  *uint256.Int
	feeIn     *uint256.Int
	feeOut    *uint256.Int
}

// mulDiv sets z to floor(x*y/d), or ceil when up, with a 512-bit product. It fails when the result exceeds 256 bits
// or d is zero.
func mulDiv(z, x, y, d *uint256.Int, up bool) error {
	if d.IsZero() {
		return ErrZeroVirtualReserve
	}
	var rem uint256.Int
	if up {
		rem.MulMod(x, y, d)
	}
	if _, overflow := z.MulDivOverflow(x, y, d); overflow {
		return ErrOverflow
	}
	if !rem.IsZero() {
		if _, overflow := z.AddOverflow(z, u256.U1); overflow {
			return ErrOverflow
		}
	}
	return nil
}

// feeInclusive returns ceil(amount*fee/HBPS) — fee taken out of a gross amount.
func feeInclusive(amount, fee *uint256.Int) (*uint256.Int, error) {
	z := new(uint256.Int)
	return z, mulDiv(z, amount, fee, hbps, true)
}

// feeExclusive returns ceil(amount*fee/(HBPS-fee)) — fee added on top of a net amount. fee must be below HBPS.
func feeExclusive(amount, fee *uint256.Int) (*uint256.Int, error) {
	var denom uint256.Int
	denom.Sub(hbps, fee)
	z := new(uint256.Int)
	return z, mulDiv(z, amount, fee, &denom, true)
}

// sqrtSum returns floor(sqrt(a*a + b*c)) for a 512-bit sum, by Newton's method from above: a + b*c/2a is at least
// the root, and every step needs only floor(sum/s).
func sqrtSum(a, b, c *uint256.Int) (*uint256.Int, error) {
	s := new(uint256.Int)
	if a.IsZero() { // then b*c is zero too: see liquidity
		return s, nil
	}
	var twoA, step, q, q2, r, r2 uint256.Int
	if _, overflow := twoA.AddOverflow(a, a); overflow {
		return nil, ErrOverflow
	}
	if err := mulDiv(&step, b, c, &twoA, true); err != nil {
		return nil, err
	}
	if _, overflow := s.AddOverflow(a, &step); overflow {
		return nil, ErrOverflow
	}
	for {
		if err := mulDiv(&q, a, a, s, false); err != nil {
			return nil, err
		}
		if err := mulDiv(&q2, b, c, s, false); err != nil {
			return nil, err
		}
		r.MulMod(a, a, s)
		r2.MulMod(b, c, s)
		if _, carry := r.AddOverflow(&r, &r2); carry || !r.Lt(s) {
			q2.AddUint64(&q2, 1)
		}
		if _, overflow := q.AddOverflow(&q, &q2); overflow || !q.Lt(s) {
			return s, nil
		}
		// (s+q)/2 without overflow
		s.Add(&q, r.Rsh(r.Sub(s, &q), 1))
	}
}

// liquidity mirrors the on-chain `_liquidity`: the concentrated-curve
// liquidity L and floor/ceil of sqrt(alpha*price). px_y^2 and delta can
// exceed 2^256, hence the 512-bit square root. alpha must exceed bps.
func liquidity(x, y, p, alpha *uint256.Int) (l, sqrtAP, ceilSqrtAP *uint256.Int, err error) {
	var alphaMinusBps, pxTerm, pxY, yScaled, inner, tmp uint256.Int
	if _, underflow := alphaMinusBps.SubOverflow(alpha, bps); underflow {
		return nil, nil, nil, ErrInvalidAlpha
	}

	_, o1 := pxTerm.MulOverflow(p, x)
	_, o2 := yScaled.MulOverflow(y, precision)
	_, o3 := pxY.AddOverflow(&yScaled, &pxTerm)
	_, o4 := tmp.MulOverflow(&alphaMinusBps, u256.U4)
	if o1 || o2 || o3 || o4 {
		return nil, nil, nil, ErrOverflow
	}
	if err = mulDiv(&inner, &yScaled, &tmp, bps, false); err != nil {
		return nil, nil, nil, err
	}

	sqrtDelta, err := sqrtSum(&pxY, &inner, &pxTerm)
	if err != nil {
		return nil, nil, nil, err
	}

	var alphaP, scaled uint256.Int
	if _, overflow := alphaP.MulOverflow(alpha, p); overflow {
		return nil, nil, nil, ErrOverflow
	}
	if err = mulDiv(&scaled, &alphaP, precision, bps, false); err != nil {
		return nil, nil, nil, err
	}

	sqrtAP = new(uint256.Int).Sqrt(&scaled)
	ceilSqrtAP = new(uint256.Int).Set(sqrtAP)
	if tmp.Mul(sqrtAP, sqrtAP).Lt(&scaled) {
		ceilSqrtAP.AddUint64(ceilSqrtAP, 1)
	}

	var sum, denom uint256.Int
	_, o1 = sum.AddOverflow(&pxY, sqrtDelta)
	_, o2 = denom.MulOverflow(ceilSqrtAP, &alphaMinusBps)
	_, o3 = denom.AddOverflow(&denom, &denom)
	if o1 || o2 || o3 {
		return nil, nil, nil, ErrOverflow
	}
	l = new(uint256.Int)
	return l, sqrtAP, ceilSqrtAP, mulDiv(l, &sum, alpha, &denom, false)
}

// virtualReserves mirrors the on-chain `_virtual_reserves`: returns the
// virtual reserve of the input token, the virtual reserve of the output
// token, and the real reserve of the output token (rounding is
// direction-dependent to match the on-chain contract bit-for-bit).
func virtualReserves(x, y, p, alpha *uint256.Int, xToY bool) (vin, vout, rout *uint256.Int, err error) {
	l, sqrtAP, ceilSqrtAP, err := liquidity(x, y, p, alpha)
	if err != nil {
		return nil, nil, nil, err
	}

	var denom, tmp uint256.Int
	if _, overflow := denom.MulOverflow(alpha, precision); overflow {
		return nil, nil, nil, ErrOverflow
	}
	vin, vout = new(uint256.Int), new(uint256.Int)
	inReserve, outReserve := x, y
	if xToY {
		if err = mulDiv(vin, l, precision, sqrtAP, true); err == nil {
			err = mulDiv(vout, l, tmp.Mul(sqrtAP, bps), &denom, false) // sqrtAP < 2^128
		}
	} else {
		inReserve, outReserve = y, x
		if err = mulDiv(vin, l, tmp.Mul(ceilSqrtAP, bps), &denom, true); err == nil {
			err = mulDiv(vout, l, precision, ceilSqrtAP, false)
		}
	}
	if err != nil {
		return nil, nil, nil, err
	}

	_, o1 := vin.AddOverflow(vin, inReserve)
	_, o2 := vout.AddOverflow(vout, outReserve)
	if o1 || o2 {
		return nil, nil, nil, ErrOverflow
	}
	return vin, vout, new(uint256.Int).Set(outReserve), nil
}

// stablePhase mirrors the on-chain `_stable`: trades the pool toward 50/50
// value at the flat oracle price before handing the remainder to the
// concentrated curve.
func stablePhase(reserveX, reserveY, amount, price, alpha *uint256.Int, xToY bool) (
	vin, vout, rout, stableIn, stableOut *uint256.Int, err error,
) {
	rx, ry := *reserveX, *reserveY
	stableIn, stableOut = new(uint256.Int), new(uint256.Int)

	var pRx, ryPrecision, target, tmp uint256.Int
	_, o1 := pRx.MulOverflow(price, &rx)
	_, o2 := ryPrecision.MulOverflow(&ry, precision)
	if o1 || o2 {
		return nil, nil, nil, nil, nil, ErrOverflow
	}

	if xToY && pRx.Lt(&ryPrecision) {
		target.Sub(&ryPrecision, &pRx)
		target.Div(&target, tmp.Lsh(price, 1))
		stableIn.Set(u256.Min(amount, &target))
		if err = mulDiv(stableOut, stableIn, price, precision, false); err != nil {
			return nil, nil, nil, nil, nil, err
		}
		rx.Add(&rx, stableIn)  // stableIn <= ry*1e24/2price
		ry.Sub(&ry, stableOut) // stableOut <= ry/2
	} else if !xToY && pRx.Gt(&ryPrecision) {
		target.Sub(&pRx, &ryPrecision)
		target.Div(&target, tmp.Lsh(precision, 1))
		stableIn.Set(u256.Min(amount, &target))
		if err = mulDiv(stableOut, stableIn, precision, price, false); err != nil {
			return nil, nil, nil, nil, nil, err
		}
		rx.Sub(&rx, stableOut) // stableOut <= rx/2
		ry.Add(&ry, stableIn)
	}

	vin, vout, rout, err = virtualReserves(&rx, &ry, price, alpha, xToY)
	return vin, vout, rout, stableIn, stableOut, err
}

// getQuote mirrors the on-chain `getQuote` (verified bit-exact against it per
// native.md): stable-phase + concentrated-curve pricing, with the input
// capped (partial fill) when the curve would pay out more than the pool
// holds, and fees always denominated in tokenY.
func getQuote(reserveX, reserveY, amountIn *uint256.Int, xToY bool, price, fee, alpha *uint256.Int) (*quote, error) {
	if amountIn.IsZero() {
		return nil, ErrInvalidAmountIn
	}

	actualIn := new(uint256.Int).Set(amountIn)
	feeIn, feeOut := new(uint256.Int), new(uint256.Int)

	var err error
	netAmountIn := new(uint256.Int).Set(amountIn)
	if !xToY {
		if feeIn, err = feeInclusive(amountIn, fee); err != nil {
			return nil, err
		}
		if !feeIn.Lt(amountIn) {
			return nil, ErrInvalidAmountIn
		}
		netAmountIn.Sub(amountIn, feeIn)
	}

	vin, vout, rout, stableIn, stableOut, err := stablePhase(reserveX, reserveY, netAmountIn, price, alpha, xToY)
	if err != nil {
		return nil, err
	}

	var remaining, denom uint256.Int
	remaining.Sub(netAmountIn, stableIn) // stableIn <= netAmountIn

	if _, overflow := denom.AddOverflow(vin, &remaining); overflow {
		return nil, ErrOverflow
	}
	if denom.IsZero() {
		return nil, ErrInvalidAmountOut
	}
	var curveOut uint256.Int
	if err := mulDiv(&curveOut, &remaining, vout, &denom, false); err != nil {
		return nil, err
	}

	amountOut := new(uint256.Int)
	if curveOut.Gt(rout) {
		if rout.IsZero() {
			return nil, ErrInsufficientLiquidity
		}

		var voutMinusRout, extraIn uint256.Int
		if _, underflow := voutMinusRout.SubOverflow(vout, rout); underflow || voutMinusRout.IsZero() {
			return nil, ErrInsufficientLiquidity
		}

		amountOut.Add(stableOut, rout)

		if err := mulDiv(&extraIn, vin, rout, &voutMinusRout, true); err != nil {
			return nil, err
		}
		actualIn.Add(stableIn, &extraIn) // extraIn <= remaining
	} else {
		amountOut.Add(stableOut, &curveOut)
	}

	if xToY {
		if feeOut, err = feeInclusive(amountOut, fee); err != nil {
			return nil, err
		}
		if !feeOut.Lt(amountOut) {
			return nil, ErrInvalidAmountOut
		}
		amountOut.Sub(amountOut, feeOut)
	} else if curveOut.Gt(rout) {
		if feeIn, err = feeExclusive(actualIn, fee); err != nil {
			return nil, err
		}
		actualIn.Add(actualIn, feeIn) // at most amountIn
	}

	if amountOut.IsZero() {
		return nil, ErrInvalidAmountOut
	}

	return &quote{amountOut: amountOut, actualIn: actualIn, feeIn: feeIn, feeOut: feeOut}, nil
}
