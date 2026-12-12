package erc4626

import (
	"math/big"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/pkg/errors"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	bignum "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type PoolSimulator struct {
	pool.Pool
	Extra
	StaticExtra
	poolTimestamp int64
}

var _ = pool.RegisterFactory(DexType, NewPoolSimulatorFromParams)

// NewPoolSimulatorFromParams is the registered factory. Without Opts.StaleCheck (indexing) MaxAge is zeroed,
// so deposits never fail on pool age.
func NewPoolSimulatorFromParams(params pool.FactoryParams) (*PoolSimulator, error) {
	s, err := NewPoolSimulator(params.EntityPool)
	if err != nil {
		return nil, err
	}
	if !params.Opts.StaleCheck {
		s.MaxAge = 0
	} else if s.MaxAge > 0 {
		// stale() refuses deposits and redeems once poolTimestamp+MaxAge has passed.
		s.SetExpiresAt(pool.StaleAt(s.poolTimestamp, time.Duration(s.MaxAge)*time.Second))
	}
	return s, nil
}

func NewPoolSimulator(p entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return nil, err
	}

	var staticExtra StaticExtra
	if p.StaticExtra != "" {
		if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
			return nil, err
		}
	}

	return &PoolSimulator{
		Info: pool.PoolInfo{
			Address:     p.Address,
			Exchange:    p.Exchange,
			Type:        p.Type,
			Tokens:      lo.Map(p.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
			Reserves:    lo.Map(p.Reserves, func(r string, _ int) *big.Int { return bignum.NewBig(r) }),
			BlockNumber: p.BlockNumber,
		},
		Extra:         extra,
		poolTimestamp: p.Timestamp,
		StaticExtra:   staticExtra,
	}, nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenIn, tokenOut := params.TokenAmountIn.Token, params.TokenOut

	swapType, err := s.getSwapType(tokenIn, tokenOut)
	if err != nil {
		return nil, err
	}

	isDeposit := swapType == Deposit

	var amountOut *uint256.Int
	if s.FraxConversion != nil {
		amountOut, err = s.fraxAmount(params.TokenAmountIn.Amount, isDeposit, false)
		if err != nil {
			return nil, err
		}
	} else if isDeposit {
		amountIn := uint256.MustFromBig(params.TokenAmountIn.Amount)
		if s.stale() {
			return nil, ErrERC4626StalePoolData
		} else if s.DepositsPaused {
			return nil, ErrERC4626DepositsPaused
		} else if s.MaxDeposit != nil && amountIn.Gt(s.MaxDeposit) {
			return nil, ErrERC4626DepositMoreThanMax
		} else if s.MinDeposit != nil && amountIn.Lt(s.MinDeposit) {
			return nil, ErrERC4626DepositLessThanMin
		}
		amountOut, err = GetClosestRate(s.DepositRates, amountIn, false)
		if err != nil {
			return nil, ErrInvalidDepositRate
		} else if s.MintHeadroom != nil && amountOut.Gt(s.MintHeadroom) {
			return nil, ErrERC4626MintMoreThanMax
		}
	} else {
		amountIn := uint256.MustFromBig(params.TokenAmountIn.Amount)
		if s.MaxRedeem != nil && amountIn.Gt(s.MaxRedeem) {
			return nil, ErrERC4626RedeemMoreThanMax
		}
		amountOut, err = GetClosestRate(s.RedeemRates, amountIn, false)
		if err != nil {
			return nil, ErrInvalidRedeemRate
		}
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{
			Token:  tokenOut,
			Amount: amountOut.ToBig(),
		},
		Fee: &pool.TokenAmount{
			Token:  tokenOut,
			Amount: bignum.ZeroBI,
		},
		Gas: int64(lo.Ternary(isDeposit, s.Gas.Deposit, s.Gas.Redeem)),
	}, nil
}

func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	tokenIn, tokenOut := params.TokenIn, params.TokenAmountOut.Token

	swapType, err := s.getSwapType(tokenIn, tokenOut)
	if err != nil {
		return nil, err
	}

	isDeposit := swapType == Deposit

	var amountIn *uint256.Int
	if s.FraxConversion != nil {
		amountIn, err = s.fraxAmount(params.TokenAmountOut.Amount, isDeposit, true)
		if err != nil {
			return nil, err
		}
	} else if isDeposit {
		amountOut := uint256.MustFromBig(params.TokenAmountOut.Amount)
		amountIn, err = GetClosestRate(s.DepositRates, amountOut, true)
		if s.stale() {
			return nil, ErrERC4626StalePoolData
		} else if s.DepositsPaused {
			return nil, ErrERC4626DepositsPaused
		} else if err != nil {
			return nil, ErrInvalidDepositRate
		} else if s.MintHeadroom != nil && amountOut.Gt(s.MintHeadroom) {
			return nil, ErrERC4626MintMoreThanMax
		} else if s.MaxDeposit != nil && amountIn.Gt(s.MaxDeposit) {
			return nil, ErrERC4626DepositMoreThanMax
		} else if s.MinDeposit != nil && amountIn.Lt(s.MinDeposit) {
			return nil, ErrERC4626DepositLessThanMin
		}
	} else {
		amountIn, err = GetClosestRate(s.RedeemRates, uint256.MustFromBig(params.TokenAmountOut.Amount), true)
		if err != nil {
			return nil, ErrInvalidRedeemRate
		} else if s.MaxRedeem != nil && amountIn.Gt(s.MaxRedeem) {
			return nil, ErrERC4626RedeemMoreThanMax
		}
	}

	return &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{
			Token:  tokenIn,
			Amount: amountIn.ToBig(),
		},
		Fee: &pool.TokenAmount{
			Token:  tokenOut,
			Amount: bignum.ZeroBI,
		},
		Gas: int64(lo.Ternary(isDeposit, s.Gas.Deposit, s.Gas.Redeem)),
	}, nil
}

// stale: the limits were last read more than MaxAge ago (off when MaxAge is 0).
func (s *PoolSimulator) stale() bool {
	return s.MaxAge > 0 && s.poolTimestamp+s.MaxAge < time.Now().Unix()
}

func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	if s.MaxDeposit != nil {
		cloned.MaxDeposit = new(uint256.Int).Set(s.MaxDeposit)
	}
	if s.MaxRedeem != nil {
		cloned.MaxRedeem = new(uint256.Int).Set(s.MaxRedeem)
	}
	if s.MintHeadroom != nil {
		cloned.MintHeadroom = new(uint256.Int).Set(s.MintHeadroom)
	}
	return &cloned
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	tokenAmountIn, tokenAmountOut := params.TokenAmountIn, params.TokenAmountOut
	swapType, err := s.getSwapType(tokenAmountIn.Token, tokenAmountOut.Token)
	if err != nil {
		return
	}

	if s.FraxConversion != nil {
		s.updateFraxInventory(params)
		return
	}
	if swapType == Deposit {
		if s.MaxDeposit != nil {
			s.MaxDeposit = new(uint256.Int).Sub(s.MaxDeposit, uint256.MustFromBig(tokenAmountIn.Amount))
		}
		if s.MintHeadroom != nil {
			s.MintHeadroom = new(uint256.Int).Sub(s.MintHeadroom, uint256.MustFromBig(tokenAmountOut.Amount))
		}
	} else if s.MaxRedeem != nil {
		s.MaxRedeem = new(uint256.Int).Sub(s.MaxRedeem, uint256.MustFromBig(tokenAmountIn.Amount))
	}
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	isDeposit, _ := s.getSwapType(tokenIn, tokenOut)
	return Meta{
		BlockNumber:   s.Info.BlockNumber,
		IsNativeAsset: s.IsNativeAsset,
		IsDeposit:     isDeposit == Deposit,
	}
}

func (s *PoolSimulator) CanSwapTo(address string) []string {
	tokenOutIndex := s.GetTokenIndex(address)

	if tokenOutIndex < 0 {
		return []string{}
	}

	if (s.Gas.Deposit > 0 && tokenOutIndex == 0) ||
		(s.Gas.Redeem > 0 && tokenOutIndex == 1) {
		return []string{s.Info.Tokens[1-tokenOutIndex]}
	}

	return []string{}
}

func (s *PoolSimulator) CanSwapFrom(address string) []string {
	tokenInIndex := s.GetTokenIndex(address)

	if tokenInIndex < 0 {
		return []string{}
	}

	if (s.Gas.Deposit > 0 && tokenInIndex == 1) ||
		(s.Gas.Redeem > 0 && tokenInIndex == 0) {
		return []string{s.Info.Tokens[1-tokenInIndex]}
	}

	return []string{}
}

func (s *PoolSimulator) SwapReceiveNativeIn(tokenIn, tokenOut string, chainId valueobject.ChainID) bool {
	meta := s.GetMetaInfo(tokenIn, tokenOut).(Meta)
	return meta.IsNativeAsset && valueobject.IsWrappedNative(tokenIn, chainId)
}

func (s *PoolSimulator) SwapReturnNativeOut(tokenIn, tokenOut string, chainId valueobject.ChainID) bool {
	meta := s.GetMetaInfo(tokenIn, tokenOut).(Meta)
	return meta.IsNativeAsset && valueobject.IsWrappedNative(tokenOut, chainId)
}

func (s *PoolSimulator) getSwapType(tokenIn string, tokenOut string) (SwapType, error) {
	tokenInIndex, tokenOutIndex := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 || tokenInIndex == tokenOutIndex {
		return None, errors.Wrapf(ErrInvalidToken, "tokenIn: %s, tokenOut: %s", tokenIn, tokenOut)
	}

	swapType := lo.Ternary(tokenInIndex < tokenOutIndex, Redeem, Deposit)

	if swapType == Redeem && s.Gas.Redeem == 0 || swapType == Deposit && s.Gas.Deposit == 0 {
		return None, errors.Wrapf(ErrUnsupportedSwap, "unsupported swap type: %v", swapType)
	}

	return swapType, nil
}
