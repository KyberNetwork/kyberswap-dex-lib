package swapbasedperp

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// VaultUtils
// https://github.com/gmx-io/gmx-contracts/blob/master/contracts/core/VaultUtils.sol
type VaultUtils struct {
	vault *Vault `msgpack:"-"`
}

func NewVaultUtils(vault *Vault) *VaultUtils {
	return &VaultUtils{
		vault: vault,
	}
}

func (u *VaultUtils) GetSwapFeeBasisPoints(tokenIn string, tokenOut string, usdbAmount *uint256.Int) *uint256.Int {
	isStableSwap := u.vault.StableTokens[tokenIn] && u.vault.StableTokens[tokenOut]

	var baseBps *uint256.Int
	if isStableSwap {
		baseBps = u.vault.StableSwapFeeBasisPoints
	} else {
		baseBps = u.vault.SwapFeeBasisPoints
	}

	var taxBps *uint256.Int
	if isStableSwap {
		taxBps = u.vault.StableTaxBasisPoints
	} else {
		taxBps = u.vault.TaxBasisPoints
	}

	feeBasisPoints0 := u.GetFeeBasisPoints(tokenIn, usdbAmount, baseBps, taxBps, true)
	feeBasisPoints1 := u.GetFeeBasisPoints(tokenOut, usdbAmount, baseBps, taxBps, false)

	if feeBasisPoints0.Cmp(feeBasisPoints1) > 0 {
		return feeBasisPoints0
	} else {
		return feeBasisPoints1
	}
}

func (u *VaultUtils) GetFeeBasisPoints(token string, usdbDelta *uint256.Int, feeBasisPoints *uint256.Int, taxBasisPoints *uint256.Int, increment bool) *uint256.Int {
	if !u.vault.HasDynamicFees {
		return feeBasisPoints
	}

	initialAmount := u.vault.USDBAmounts[token]
	var nextAmount uint256.Int
	if increment {
		nextAmount.Add(initialAmount, usdbDelta)
	} else if !usdbDelta.Gt(initialAmount) {
		nextAmount.Sub(initialAmount, usdbDelta)
	}

	targetAmount := u.vault.GetTargetUSDBAmount(token)

	if targetAmount.IsZero() {
		return feeBasisPoints
	}

	var initialDiff, nextDiff uint256.Int
	absDiff(&initialDiff, initialAmount, targetAmount)
	absDiff(&nextDiff, &nextAmount, targetAmount)

	if nextDiff.Lt(&initialDiff) {
		rebateBps := new(uint256.Int).Mul(taxBasisPoints, &initialDiff)
		rebateBps.Div(rebateBps, targetAmount)

		if rebateBps.Gt(feeBasisPoints) {
			return big256.U0
		}
		return rebateBps.Sub(feeBasisPoints, rebateBps)
	}

	var averageDiff uint256.Int
	averageDiff.Rsh(averageDiff.Add(&initialDiff, &nextDiff), 1)

	if averageDiff.Gt(targetAmount) {
		averageDiff.Set(targetAmount)
	}

	taxBps := new(uint256.Int).Mul(taxBasisPoints, &averageDiff)
	taxBps.Div(taxBps, targetAmount)

	return taxBps.Add(feeBasisPoints, taxBps)
}

func absDiff(z, x, y *uint256.Int) {
	if x.Gt(y) {
		z.Sub(x, y)
	} else {
		z.Sub(y, x)
	}
}
