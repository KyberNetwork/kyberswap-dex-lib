package wombatlsd

import (
	"fmt"
	"strings"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/wombat"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

func Swap(
	fromToken string,
	toToken string,
	fromAmount *uint256.Int,
	paused bool,
	haircutRate, ampFactor, startCovRatio, endCovRatio *uint256.Int,
	assetMap map[string]wombat.Asset,
) (actualToAmount, haircut, newFromAssetCash, newToAssetCash *uint256.Int, err error) {
	defer func() {
		if r := recover(); r != nil {
			actualToAmount, haircut, newFromAssetCash, newToAssetCash = nil, nil, nil, nil
			err = fmt.Errorf("swap failed: %v", r)
		}
	}()

	if paused {
		return nil, nil, nil, nil, ErrWombatPoolAlreadyPaused
	}
	if err := checkSameAddress(fromToken, toToken); err != nil {
		return nil, nil, nil, nil, err
	}
	if fromAmount.IsZero() {
		return nil, nil, nil, nil, ErrFromAmountIsZero
	}

	fromAsset, err := assetOf(fromToken, assetMap)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	toAsset, err := assetOf(toToken, assetMap)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	if fromAsset.IsPause {
		return nil, nil, nil, nil, ErrWombatAssetAlreadyPaused
	}

	fromAmount = wombat.ToWAD(fromAmount, fromAsset.UnderlyingTokenDecimals)
	actualToAmount, haircut, err = highCovRatioFeePoolV2QuoteFrom(fromAsset, toAsset, fromAmount, haircutRate, ampFactor, startCovRatio, endCovRatio)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	newFromAssetCash = wombat.Add(fromAsset.Cash, fromAmount)
	// a negative cash is below the 1% coverage floor too
	newToAssetCash, underflow := new(uint256.Int).SubOverflow(toAsset.Cash, wombat.Add(actualToAmount, haircut))
	if underflow || wombat.WDiv(newToAssetCash, toAsset.Liability).Lt(minCovRatio) {
		return nil, nil, nil, nil, ErrWombatForbidden
	}

	actualToAmount = wombat.FromWAD(actualToAmount, toAsset.UnderlyingTokenDecimals)
	if !fromAmount.IsZero() {
		haircut = wombat.FromWAD(haircut, toAsset.UnderlyingTokenDecimals)
	} else {
		haircut = wombat.FromWAD(haircut, fromAsset.UnderlyingTokenDecimals)
	}

	return actualToAmount, haircut, newFromAssetCash, newToAssetCash, nil
}

// highCovRatioFeePoolV2QuoteFrom quotes a non-negative fromAmount (the only sign a swap has).
func highCovRatioFeePoolV2QuoteFrom(
	fromAsset wombat.Asset,
	toAsset wombat.Asset,
	fromAmount, haircutRate, ampFactor, startCovRatio, endCovRatio *uint256.Int,
) (*uint256.Int, *uint256.Int, error) {
	actualToAmount, haircut, err := poolV2QuoteFrom(fromAsset, toAsset, fromAmount, haircutRate, ampFactor)
	if err != nil {
		return nil, nil, err
	}

	finalFromAssetCovRatio := wombat.WDiv(wombat.Add(fromAsset.Cash, fromAmount), fromAsset.Liability)
	if finalFromAssetCovRatio.Gt(startCovRatio) {
		fee, err := getHighCovRatioFee(wombat.WDiv(fromAsset.Cash, fromAsset.Liability), finalFromAssetCovRatio,
			startCovRatio, endCovRatio)
		if err != nil {
			return nil, nil, err
		}
		highCovRatioFee := wombat.WMul(fee, actualToAmount)
		actualToAmount = wombat.Sub(actualToAmount, highCovRatioFee)
		haircut = wombat.Add(haircut, highCovRatioFee)
	}

	return actualToAmount, haircut, nil
}

func poolV2QuoteFrom(
	fromAsset wombat.Asset,
	toAsset wombat.Asset,
	fromAmount, haircutRate, ampFactor *uint256.Int,
) (*uint256.Int, *uint256.Int, error) {
	newFromAmount := fromAmount
	fromCash := fromAsset.Cash
	fromLiability := fromAsset.Liability
	toCash := toAsset.Cash

	scaleFactor := dynamicPoolV2QuoteFactor(fromAsset, toAsset)
	if !scaleFactor.Eq(big256.BONE) {
		fromCash = wombat.Div(wombat.Mul(fromCash, scaleFactor), big256.BONE)
		fromLiability = wombat.Div(wombat.Mul(fromLiability, scaleFactor), big256.BONE)
		newFromAmount = wombat.Div(wombat.Mul(newFromAmount, scaleFactor), big256.BONE)
	}

	idealToAmount, err := swapQuoteFunc(
		fromCash, toCash,
		fromLiability, toAsset.Liability,
		newFromAmount, ampFactor,
	)
	if err != nil {
		return nil, nil, err
	}

	if newFromAmount.IsZero() {
		return idealToAmount, new(uint256.Int), nil
	}
	if toCash.Lt(idealToAmount) {
		return nil, nil, ErrCashNotEnough
	}

	haircut := wombat.WMul(idealToAmount, haircutRate)

	return wombat.Sub(idealToAmount, haircut), haircut, nil
}

func getHighCovRatioFee(initCovRatio, finalCovRatio, startCovRatio, endCovRatio *uint256.Int) (*uint256.Int, error) {
	if finalCovRatio.Gt(endCovRatio) {
		return nil, ErrCovRatioLimitExceeded
	} else if !finalCovRatio.Gt(startCovRatio) || !finalCovRatio.Gt(initCovRatio) {
		return new(uint256.Int), nil
	}

	a := new(uint256.Int)
	if initCovRatio.Gt(startCovRatio) {
		d := wombat.Sub(initCovRatio, startCovRatio)
		a = wombat.Mul(d, d)
	}
	d := wombat.Sub(finalCovRatio, startCovRatio)
	b := wombat.Mul(d, d)
	x := wombat.Div(wombat.Sub(b, a), wombat.Sub(finalCovRatio, initCovRatio))

	return wombat.WDiv(x.Rsh(x, 1), wombat.Sub(endCovRatio, startCovRatio)), nil
}

func dynamicPoolV2QuoteFactor(fromAsset, toAsset wombat.Asset) *uint256.Int {
	// theoretically we should multiply toCash, toLiability and idealToAmount by toAssetRelativePrice
	// however we simplify the calculation by dividing "from amounts" by toAssetRelativePrice
	return wombat.Div(wombat.Mul(big256.BONE, fromAsset.RelativePrice), toAsset.RelativePrice)
}

func swapQuoteFunc(ax, ay, lx, ly, dx, a *uint256.Int) (*uint256.Int, error) {
	if lx.IsZero() || ly.IsZero() {
		return nil, ErrCoreUnderflow
	}
	// d = ax + ay - a * (lx^2/ax + ly^2/ay) and b are signed: magnitude and sign
	sum := wombat.Add(ax, ay)
	w := wombat.WMul(a, wombat.Add(wombat.Div(wombat.Mul(lx, lx), ax), wombat.Div(wombat.Mul(ly, ly), ay)))
	var d uint256.Int
	_, dNeg := d.SubOverflow(sum, w)
	if dNeg {
		d.Neg(&d)
	}

	rx := wombat.WDiv(wombat.Add(ax, dx), lx)
	// u = lx * (rx - a/rx) / ly, floored
	var t uint256.Int
	_, tNeg := t.SubOverflow(rx, wombat.WDiv(a, rx))
	if tNeg {
		t.Neg(&t)
	}
	u := floorDiv(wombat.Mul(lx, &t), tNeg, ly)

	// v = WDiv(d, ly), floored: (d*WAD + ly/2) / ly
	n := wombat.Mul(&d, big256.BONE)
	nNeg, overflow := big256.AddSigned(n, dNeg, new(uint256.Int).Rsh(ly, 1))
	if overflow {
		return nil, wombat.ErrMathOverflow
	}
	v := floorDiv(n, nNeg, ly)

	// b = u - v; u and v are int256 in the contract
	b := new(uint256.Int).Sub(u, v) // two's complement
	bNeg := b.Sign() < 0
	if bNeg {
		b.Neg(b)
	}

	ry := solveQuad(b, bNeg, a)
	dy := wombat.WMul(ly, ry)
	if dy.Lt(ay) {
		return dy.Sub(ay, dy), nil
	}
	return dy.Sub(dy, ay), nil
}

// floorDiv divides a magnitude of the given sign by y > 0, rounding down, into two's complement.
func floorDiv(x *uint256.Int, neg bool, y *uint256.Int) *uint256.Int {
	var q, r uint256.Int
	q.DivMod(x, y, &r)
	if neg {
		if !r.IsZero() {
			q.AddUint64(&q, 1)
		}
		q.Neg(&q)
	}
	return &q
}

// solveQuad returns (sqrt(b^2 + 4c*WAD) - b) / 2, given b as a magnitude and sign.
func solveQuad(b *uint256.Int, bNeg bool, c *uint256.Int) *uint256.Int {
	z := signedSafeMathSqrt(wombat.Add(wombat.Mul(b, b), wombat.Mul(wombat.Mul(c, big256.U4), big256.BONE)), b)
	if bNeg {
		z = wombat.Add(z, b)
	} else {
		z = wombat.Sub(z, b) // sqrt >= b, so no underflow
	}
	return z.Rsh(z, 1)
}

func checkSameAddress(from, to string) error {
	if strings.EqualFold(from, to) {
		return ErrTheSameAddress
	}

	return nil
}

func assetOf(token string, assetMap map[string]wombat.Asset) (wombat.Asset, error) {
	asset, ok := assetMap[token]
	if !ok {
		return wombat.Asset{}, ErrAssetIsNotExist
	}

	return asset, nil
}

// signedSafeMathSqrt is the Babylonian sqrt of y, starting from |guess| when it is in (0, y].
func signedSafeMathSqrt(y, guess *uint256.Int) *uint256.Int {
	z := new(uint256.Int)
	if y.CmpUint64(3) > 0 {
		if !guess.IsZero() && !guess.Gt(y) {
			z.Set(guess)
		} else {
			z.Set(y)
		}
		var x, q uint256.Int
		x.Rsh(x.Add(q.Div(y, z), z), 1)
		for !x.Eq(z) {
			z.Set(&x)
			x.Rsh(x.Add(q.Div(y, &x), &x), 1)
		}
	} else if !y.IsZero() {
		z.SetOne()
	}

	return z
}
