package monolith

import (
	"math/big"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	bignum "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

// nowFn returns the block timestamp estimate; replaced in tests.
var nowFn = defaultNow

func defaultNow() uint64 { return uint64(time.Now().Unix()) }

// PoolSimulator models a Monolith Lender PSM. Tokens: [coin, psmAsset]. Buy: psmAsset -> coin
// (mint); sell: coin -> psmAsset (burn).
type PoolSimulator struct {
	pool.Pool
	Extra
	StaticExtra
}

func NewPoolSimulator(p entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(p.Extra), &extra); err != nil {
		return nil, err
	}
	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(p.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}
	if extra.FreePsmAssets == nil {
		return nil, ErrInvalidSwapInfo
	}

	return &PoolSimulator{
		Pool: pool.Pool{Info: pool.PoolInfo{
			Address:     p.Address,
			Exchange:    p.Exchange,
			Type:        p.Type,
			Tokens:      lo.Map(p.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address }),
			Reserves:    lo.Map(p.Reserves, func(r string, _ int) *big.Int { return bignum.NewBig(r) }),
			BlockNumber: p.BlockNumber,
		}},
		Extra:       extra,
		StaticExtra: staticExtra,
	}, nil
}

// assetToCoin mirrors the decimals scaling in Lender.getBuyAmountOut.
func (s *PoolSimulator) assetToCoin(res, assets *uint256.Int) (*uint256.Int, error) {
	switch d := uint(s.AssetDecimals); {
	case d > coinDecimals:
		return res.Div(assets, u256.TenPow(d-coinDecimals)), nil
	case d < coinDecimals:
		if _, o := res.MulOverflow(assets, u256.TenPow(coinDecimals-d)); o {
			return nil, ErrOverflow
		}
		return res, nil
	}
	return res.Set(assets), nil
}

// coinToAsset mirrors the decimals scaling in Lender.getSellAmountOut.
func (s *PoolSimulator) coinToAsset(res, coins *uint256.Int) (*uint256.Int, error) {
	switch d := uint(s.AssetDecimals); {
	case d < coinDecimals:
		return res.Div(coins, u256.TenPow(coinDecimals-d)), nil
	case d > coinDecimals:
		if _, o := res.MulOverflow(coins, u256.TenPow(d-coinDecimals)); o {
			return nil, ErrOverflow
		}
		return res, nil
	}
	return res.Set(coins), nil
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenIn, tokenOut := params.TokenAmountIn.Token, params.TokenOut
	idxIn, idxOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenOut)
	if idxIn < 0 || idxOut < 0 || idxIn == idxOut {
		return nil, ErrInvalidToken
	}
	amountIn, overflow := uint256.FromBig(params.TokenAmountIn.Amount)
	if overflow {
		return nil, ErrOverflow
	}
	if amountIn.IsZero() {
		return nil, ErrZeroAmount
	}

	now := nowFn()
	isBuy := idxIn == 1
	var amountOut, fee, assets, shares uint256.Int
	var err error
	var chi uint256.Int
	hasVault := s.Vault != ""
	if hasVault {
		if chi, err = chiAt(s.Chi, s.Ssr, s.Rho, now); err != nil {
			return nil, err
		}
	}

	if isBuy {
		if now >= s.Deadline {
			return nil, ErrDeadlinePassed
		}
		assets.Set(amountIn)
		if hasVault {
			if !s.VaultTotalSupply.Gt(s.VaultMinTotalSupply) {
				return nil, ErrVaultSupplyTooLow
			}
			// vault.deposit: shares = assets * RAY / chi; redeemable = shares * chi / RAY.
			if _, o := shares.MulOverflow(amountIn, ray); o {
				return nil, ErrOverflow
			}
			shares.Div(&shares, &chi)
			if shares.IsZero() {
				return nil, ErrZeroAmount
			}
			if _, o := assets.MulOverflow(&shares, &chi); o {
				return nil, ErrOverflow
			}
			assets.Div(&assets, ray)
		}
		if _, err = s.assetToCoin(&amountOut, &assets); err != nil {
			return nil, err
		}
		if bps := buyFeeBps(s.DeployTimestamp, s.Deadline, now); bps > 0 {
			if _, o := fee.MulOverflow(&amountOut, uint256.NewInt(bps)); o {
				return nil, ErrOverflow
			}
			fee.Div(&fee, u256.TenPow(4))
			amountOut.Sub(&amountOut, &fee)
		}
	} else {
		if _, err = s.coinToAsset(&assets, amountIn); err != nil {
			return nil, err
		}
		if s.FreePsmAssets.Lt(&assets) {
			return nil, ErrInsufficientLiquidity
		}
		amountOut.Set(&assets)
		if hasVault {
			// vault.convertToShares(assets) rounds down; redeem pays shares * chi / RAY.
			if _, o := shares.MulOverflow(&assets, ray); o {
				return nil, ErrOverflow
			}
			shares.Div(&shares, &chi)
			if shares.Gt(s.LenderShares) {
				return nil, ErrInsufficientLiquidity
			}
			if _, o := amountOut.MulOverflow(&shares, &chi); o {
				return nil, ErrOverflow
			}
			amountOut.Div(&amountOut, ray)
		}
	}
	if amountOut.IsZero() {
		return nil, ErrZeroAmount
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: tokenOut, Amount: amountOut.ToBig()},
		Fee:            &pool.TokenAmount{Token: s.Info.Tokens[0], Amount: fee.ToBig()},
		Gas:            lo.Ternary(isBuy, buyGas, sellGas),
		SwapInfo:       &SwapInfo{IsBuy: isBuy, Assets: &assets, Shares: &shares},
	}, nil
}

func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	info, ok := params.SwapInfo.(*SwapInfo)
	if !ok {
		return
	}
	free := new(uint256.Int)
	if info.IsBuy {
		free.Add(s.FreePsmAssets, info.Assets)
	} else {
		free.Sub(s.FreePsmAssets, info.Assets)
	}
	s.FreePsmAssets = free
	if s.Vault != "" {
		supply, shares := new(uint256.Int), new(uint256.Int)
		if info.IsBuy {
			supply.Add(s.VaultTotalSupply, info.Shares)
			shares.Add(s.LenderShares, info.Shares)
		} else {
			supply.Sub(s.VaultTotalSupply, info.Shares)
			shares.Sub(s.LenderShares, info.Shares)
		}
		s.VaultTotalSupply, s.LenderShares = supply, shares
	}
}

// CloneState is shallow: UpdateBalance replaces the uint256 pointers instead of mutating them.
func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return Meta{BlockNumber: s.Info.BlockNumber}
}
