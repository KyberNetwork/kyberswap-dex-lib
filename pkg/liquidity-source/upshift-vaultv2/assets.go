package upshiftvaultv2

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Asset is one whitelisted non-reference deposit asset, priced by the whitelist's oracle.
type Asset struct {
	Rate    *uint256.Int `json:"r"` // oracle answer: asset units per reference unit
	Balance *uint256.Int `json:"b"` // vault balance, part of the valuation
	// Expiry is updatedAt + maxOracleUpdatesDuration; 0 when the oracle answer is unusable.
	Expiry         int64 `json:"e"`
	Decimals       uint8 `json:"d"`
	OracleDecimals uint8 `json:"od"`
}

// usable mirrors the oracle checks; now = 0 (StaleCheck off) skips the age check.
func (a *Asset) usable(now int64) bool {
	return a.Expiry != 0 && now <= a.Expiry
}

// toReference ports EnableOnlyAssetsWhitelist._fromInputAssetToReferenceAsset for 6 and 18 decimal
// reference assets, keeping its order of floors. Checked multiplications, as the chain reverts.
func (a *Asset) toReference(res, amount *uint256.Int, refDecimals uint8) error {
	d, od := a.Decimals, a.OracleDecimals
	if a.Rate.IsZero() || od > 18 || d > 36 || refDecimals > 36 {
		return ErrOracle
	}
	var norm, ratio uint256.Int
	norm.Set(amount)
	if od > d {
		if _, overflow := norm.MulOverflow(&norm, big256.TenPow(od-d)); overflow {
			return ErrOverflow
		}
	}
	d3 := big256.TenPow(18 - od)
	ratio.Div(big256.BONE, a.Rate) // 10^od * 10^(18-od) / answer

	mul := func(factor *uint256.Int) error {
		var overflow, overflow2 bool
		_, overflow = res.MulOverflow(factor, &norm)
		if refDecimals > od {
			_, overflow2 = res.MulOverflow(res, big256.TenPow(refDecimals-od))
		}
		if overflow || overflow2 {
			return ErrOverflow
		}
		res.Div(res, d3)
		return nil
	}
	if err := mul(&ratio); err != nil {
		return err
	}
	if d == refDecimals {
		if refDecimals == 6 && od > d {
			res.Div(res, big256.TenPow(od-d))
		} else if refDecimals > 17 {
			if err := mul(a.Rate); err != nil {
				return err
			}
			res.Div(res, big256.BONE)
		}
	}
	if refDecimals == 6 {
		switch d {
		case 18:
			res.Div(res, big256.TenPow(12))
		case 8:
			res.Div(res, big256.TenPow(2))
		}
	}
	return nil
}

// fromReference is the approximate inverse, for reserves only.
func (a *Asset) fromReference(res, amount *uint256.Int, refDecimals uint8) {
	big256.MulDivDown(res, amount, a.Rate, big256.TenPow(a.OracleDecimals))
	if a.Decimals >= refDecimals {
		res.Mul(res, big256.TenPow(a.Decimals-refDecimals))
	} else {
		res.Div(res, big256.TenPow(refDecimals-a.Decimals))
	}
}
