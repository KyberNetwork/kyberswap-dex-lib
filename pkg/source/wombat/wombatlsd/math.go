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
	return wombat.SwapDy(ax, ay, lx, ly, dx, a), nil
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
