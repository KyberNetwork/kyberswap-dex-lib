package fxsave

import (
	"math/big"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// PoolSimulator prices f(x) depositToFxSave: fxUSD/USDC -> fxBASE -> fxSAVE. Both legs are
// mints with no cap, fee or pause; fxBASE only refuses deposits while USDC is depegged.
type PoolSimulator struct {
	pool.Pool
	Extra
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}
	if extra.StablePrice == nil || extra.YieldBalance == nil || extra.StableBalance == nil ||
		extra.BaseSupply == nil || extra.SaveSupply == nil || extra.SaveAssets == nil {
		return nil, ErrNoState
	}

	return &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{
			Address:     ep.Address,
			Exchange:    ep.Exchange,
			Type:        ep.Type,
			Tokens:      lo.Map(ep.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
			Reserves:    lo.Map(ep.Reserves, func(r string, _ int) *big.Int { return bignumber.NewBig(r) }),
			BlockNumber: ep.BlockNumber,
		}},
		Extra: extra,
	}, nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	idxIn := s.GetTokenIndex(params.TokenAmountIn.Token)
	if (idxIn != idxFxUSD && idxIn != idxUSDC) || s.GetTokenIndex(params.TokenOut) != idxFxSave {
		return nil, ErrInvalidToken
	}

	var amountIn, out uint256.Int
	if amountIn.SetFromBig(params.TokenAmountIn.Amount) {
		return nil, ErrOverflow
	}

	swapInfo := SwapInfo{Shares: new(uint256.Int)}
	if err := s.deposit(&out, swapInfo.Shares, idxIn, &amountIn); err != nil {
		return nil, err
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: params.TokenOut, Amount: out.ToBig()},
		Fee:            &pool.TokenAmount{Token: params.TokenOut, Amount: bignumber.ZeroBI},
		Gas:            gas(idxIn),
		SwapInfo:       swapInfo,
	}, nil
}

// deposit mirrors FxUSDBasePool._deposit (checked muls) then ERC4626 deposit (full mulDiv).
func (s *PoolSimulator) deposit(out, shares *uint256.Int, idxIn int, amountIn *uint256.Int) error {
	if s.StablePrice.IsZero() {
		return ErrDepositClosed
	}

	var usd, tmp uint256.Int
	usd.Set(amountIn)
	if idxIn == idxUSDC {
		if _, overflow := usd.MulOverflow(amountIn, s.StablePrice); overflow {
			return ErrOverflow
		}
		usd.Div(&usd, big256.BONE)
	}

	if s.BaseSupply.IsZero() {
		shares.Set(&usd)
	} else {
		totalUSD, err := s.totalUSD()
		if err != nil {
			return err
		}
		if _, overflow := tmp.MulOverflow(&usd, s.BaseSupply); overflow {
			return ErrOverflow
		}
		shares.Div(&tmp, &totalUSD)
	}

	var supply, assets uint256.Int
	// OZ ERC4626 with offset 0: shares * (supply + 1) / (totalAssets + 1)
	big256.MulDivDown(out, shares, supply.AddUint64(s.SaveSupply, 1), assets.AddUint64(s.SaveAssets, 1))
	if out.IsZero() {
		return ErrZeroAmount
	}

	return nil
}

func (s *PoolSimulator) totalUSD() (uint256.Int, error) {
	var total uint256.Int
	if _, overflow := total.MulOverflow(s.StableBalance, s.StablePrice); overflow {
		return total, ErrOverflow
	}
	total.Div(&total, big256.BONE)
	total.Add(&total, s.YieldBalance)
	return total, nil
}

// CalcAmountIn inverts each floor with a ceil, which gives the exact minimal input.
func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	idxIn := s.GetTokenIndex(params.TokenIn)
	if (idxIn != idxFxUSD && idxIn != idxUSDC) || s.GetTokenIndex(params.TokenAmountOut.Token) != idxFxSave {
		return nil, ErrInvalidToken
	}

	var amountIn, supply, assets uint256.Int
	if amountIn.SetFromBig(params.TokenAmountOut.Amount) {
		return nil, ErrOverflow
	}
	if amountIn.IsZero() {
		return nil, ErrZeroAmount
	} else if s.StablePrice.IsZero() {
		return nil, ErrDepositClosed
	}

	// amountIn holds the target, then fxBASE shares, then USD, then the input amount
	big256.MulDivUp(&amountIn, &amountIn, assets.AddUint64(s.SaveAssets, 1), supply.AddUint64(s.SaveSupply, 1))
	if !s.BaseSupply.IsZero() {
		totalUSD, err := s.totalUSD()
		if err != nil {
			return nil, err
		}
		big256.MulDivUp(&amountIn, &amountIn, &totalUSD, s.BaseSupply)
	}
	if idxIn == idxUSDC {
		big256.MulDivUp(&amountIn, &amountIn, big256.BONE, s.StablePrice)
	}

	var out uint256.Int
	swapInfo := SwapInfo{Shares: new(uint256.Int)}
	if err := s.deposit(&out, swapInfo.Shares, idxIn, &amountIn); err != nil {
		return nil, err
	}

	return &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: params.TokenIn, Amount: amountIn.ToBig()},
		Fee:           &pool.TokenAmount{Token: params.TokenIn, Amount: bignumber.ZeroBI},
		Gas:           gas(idxIn),
		SwapInfo:      swapInfo,
	}, nil
}

func gas(idxIn int) int64 {
	if idxIn == idxUSDC {
		return gasDepositUSDC
	}
	return gasDepositFxUSD
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	swapInfo, ok := params.SwapInfo.(SwapInfo)
	if !ok {
		return
	}
	var amountIn, amountOut uint256.Int
	amountIn.SetFromBig(params.TokenAmountIn.Amount)
	amountOut.SetFromBig(params.TokenAmountOut.Amount)

	// copy-on-write: clones share these pointers
	if s.GetTokenIndex(params.TokenAmountIn.Token) == idxUSDC {
		s.StableBalance = new(uint256.Int).Add(s.StableBalance, &amountIn)
	} else {
		s.YieldBalance = new(uint256.Int).Add(s.YieldBalance, &amountIn)
	}
	s.BaseSupply = new(uint256.Int).Add(s.BaseSupply, swapInfo.Shares)
	s.SaveAssets = new(uint256.Int).Add(s.SaveAssets, swapInfo.Shares)
	s.SaveSupply = new(uint256.Int).Add(s.SaveSupply, &amountOut)
}

// CloneState is shallow: UpdateBalance replaces the pointers it changes.
func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{BlockNumber: s.Info.BlockNumber}
}

func (s *PoolSimulator) CanSwapFrom(address string) []string {
	if idx := s.GetTokenIndex(address); idx == idxFxUSD || idx == idxUSDC {
		return []string{s.Info.Tokens[idxFxSave]}
	}
	return nil
}

func (s *PoolSimulator) CanSwapTo(address string) []string {
	if s.GetTokenIndex(address) == idxFxSave {
		return []string{s.Info.Tokens[idxFxUSD], s.Info.Tokens[idxUSDC]}
	}
	return nil
}
