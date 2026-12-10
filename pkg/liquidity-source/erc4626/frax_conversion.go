package erc4626

import (
	"errors"
	"math/big"
	"slices"

	v3math "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type FraxConversion struct {
	AssetPrice uint256.Int
	SharePrice uint256.Int
	FeeFactor  uint256.Int
}

var errFraxConversion = errors.New("invalid Frax vault conversion")

func (f *FraxConversion) amount(out *uint256.Int, in *uint256.Int, deposit, inverse bool) error {
	first, second, denominator := &f.FeeFactor, &f.AssetPrice, &f.SharePrice
	if !deposit {
		first, second, denominator = &f.SharePrice, &f.FeeFactor, &f.AssetPrice
	}
	firstDenom, secondDenom := big256.BONE, denominator
	if !deposit {
		firstDenom, secondDenom = denominator, big256.BONE
	}

	// The contract charges the deposit fee before conversion and the redeem fee after conversion.
	if inverse {
		if err := v3math.MulDivRoundingUpV2(in, secondDenom, second, out); err != nil {
			return err
		}
		input := *out
		return v3math.MulDivRoundingUpV2(&input, firstDenom, first, out)
	}
	if _, overflow := out.MulDivOverflow(in, first, firstDenom); overflow {
		return errFraxConversion
	}
	if _, overflow := out.MulDivOverflow(out, second, secondDenom); overflow {
		return errFraxConversion
	}
	return nil
}

func (s *PoolSimulator) fraxAmount(amount *big.Int, deposit, inverse bool) (*uint256.Int, error) {
	if s.stale() {
		return nil, ErrERC4626StalePoolData
	}
	reserveIndex := 1
	if deposit {
		reserveIndex = 0
	}
	available, reserveOverflow := uint256.FromBig(s.Info.Reserves[reserveIndex])
	value, amountOverflow := uint256.FromBig(amount)
	if value == nil || amount.Sign() <= 0 || amountOverflow || reserveOverflow {
		return nil, errFraxConversion
	}
	var result, maxIn uint256.Int
	if inverse && value.Gt(available) {
		return nil, errFraxConversion
	}
	if err := s.FraxConversion.amount(&result, value, deposit, inverse); err != nil {
		return nil, err
	}
	if result.IsZero() {
		return nil, errFraxConversion
	}
	if !inverse {
		if result.Gt(available) {
			return nil, errFraxConversion
		}
		if result.Eq(available) {
			if err := s.FraxConversion.amount(&maxIn, available, deposit, true); err != nil || value.Gt(&maxIn) {
				return nil, errFraxConversion
			}
		}
	}
	return &result, nil
}

func (s *PoolSimulator) updateFraxInventory(params pool.UpdateBalanceParams) {
	in := s.GetTokenIndex(params.TokenAmountIn.Token)
	out := s.GetTokenIndex(params.TokenAmountOut.Token)
	reserves := slices.Clone(s.Info.Reserves)
	reserves[in] = new(big.Int).Add(reserves[in], params.TokenAmountIn.Amount)
	reserves[out] = new(big.Int).Sub(reserves[out], params.TokenAmountOut.Amount)
	s.Info.Reserves = reserves
}
