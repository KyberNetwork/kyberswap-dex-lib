package fxdx

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type FeeUtilsV2 struct {
	Address string `json:"address"`

	IsInitialized           bool         `json:"isInitialized"`
	IsActive                bool         `json:"isActive"`
	FeeMultiplierIfInactive *uint256.Int `json:"feeMultiplierIfInactive"`
	HasDynamicFees          bool         `json:"hasDynamicFees"`

	TaxBasisPoints     map[string]*uint256.Int `json:"taxBasisPoints"`
	SwapFeeBasisPoints map[string]*uint256.Int `json:"swapFeeBasisPoints"`

	Vault *Vault `json:"-" msgpack:"-"`
}

func NewFeeUtilsV2() *FeeUtilsV2 {
	return &FeeUtilsV2{
		TaxBasisPoints:     make(map[string]*uint256.Int),
		SwapFeeBasisPoints: make(map[string]*uint256.Int),
	}
}

const (
	feeUtilsV2MethodGetStates = "getStates"
	feeUtilsV2IsInitialized   = "isInitialized"
)

func (f *FeeUtilsV2) GetSwapFeeBasisPoints(
	tokenIn string,
	tokenOut string,
	usdfAmount *uint256.Int,
) (*uint256.Int, error) {
	if !f.IsInitialized {
		return nil, ErrFeeUtilsV2IsNotInitialized
	}

	feesBasisPoints0 := f.getFeeBasisPoints(tokenIn, usdfAmount, f.SwapFeeBasisPoints[tokenIn], f.TaxBasisPoints[tokenIn], true)
	feesBasisPoints1 := f.getFeeBasisPoints(tokenOut, usdfAmount, f.SwapFeeBasisPoints[tokenOut], f.TaxBasisPoints[tokenOut], false)

	if feesBasisPoints0.Gt(feesBasisPoints1) {
		return feesBasisPoints0, nil
	}

	return feesBasisPoints1, nil
}

func (f *FeeUtilsV2) getFeeBasisPoints(
	token string,
	usdfDelta *uint256.Int,
	feeBasisPoints *uint256.Int,
	taxBasisPoints *uint256.Int,
	increment bool,
) *uint256.Int {
	feeBps := feeBasisPoints
	if !f.IsActive {
		feeBps = new(uint256.Int).Mul(feeBasisPoints, f.FeeMultiplierIfInactive)
	}

	if !f.HasDynamicFees {
		return feeBps
	}

	initialAmount := f.Vault.USDFAmounts[token]
	nextAmount := new(uint256.Int).Add(initialAmount, usdfDelta)
	if !increment {
		if usdfDelta.Gt(initialAmount) {
			nextAmount = big256.U0
		} else {
			nextAmount = new(uint256.Int).Sub(initialAmount, usdfDelta)
		}
	}

	targetAmount := f.Vault.GetTargetUSDFAmount(token)
	if targetAmount.IsZero() {
		return feeBps
	}

	var initialDiff, nextDiff uint256.Int
	absDiff(&initialDiff, initialAmount, targetAmount)
	absDiff(&nextDiff, nextAmount, targetAmount)

	if nextDiff.Lt(&initialDiff) {
		rebateBps := new(uint256.Int).Mul(taxBasisPoints, &initialDiff)
		rebateBps.Div(rebateBps, targetAmount)
		if rebateBps.Gt(feeBps) {
			return big256.U0
		}
		return rebateBps.Sub(feeBps, rebateBps)
	}

	averageDiff := new(uint256.Int).Add(&initialDiff, &nextDiff)
	averageDiff.Rsh(averageDiff, 1)
	if averageDiff.Gt(targetAmount) {
		averageDiff = targetAmount
	}
	taxBps := new(uint256.Int).Mul(taxBasisPoints, averageDiff)
	taxBps.Div(taxBps, targetAmount)
	return taxBps.Add(feeBps, taxBps)
}

func absDiff(z, x, y *uint256.Int) {
	if x.Gt(y) {
		z.Sub(x, y)
	} else {
		z.Sub(y, x)
	}
}
