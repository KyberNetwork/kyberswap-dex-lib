package upshiftvaultv2

import (
	"math/big"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// PoolSimulator models Tokenized Vault V2 deposit(asset, amount, receiver) of the reference asset
// and, when Extra.Redeem is set, instantRedeem(shares, receiver). Tokens are [asset, LP token].
type PoolSimulator struct {
	pool.Pool
	Extra
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	if extra.Supply == nil || extra.Valuation == nil || extra.TotalAssets == nil || extra.MaxDeposit == nil || extra.DepositCap == nil ||
		len(entityPool.Tokens) != 2 ||
		(extra.Redeem != nil && (extra.Redeem.FeeBps == nil || extra.Redeem.MaxAmount == nil || extra.Redeem.Idle == nil)) {
		return nil, ErrInvalidExtra
	}

	return &PoolSimulator{
		Info: pool.PoolInfo{
			Address:  entityPool.Address,
			Exchange: entityPool.Exchange,
			Type:     entityPool.Type,
			Tokens: lo.Map(entityPool.Tokens,
				func(item *entity.PoolToken, _ int) string { return item.Address }),
			Reserves: lo.Map(entityPool.Reserves,
				func(item string, _ int) *big.Int { return bignumber.NewBig10(item) }),
			BlockNumber: entityPool.BlockNumber,
		},
		Extra: extra,
	}, nil
}

func (s *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	isRedeem := s.isRedeem(tokenIn, tokenOut)
	if !isRedeem && (tokenIn != s.Info.Tokens[0] || tokenOut != s.Info.Tokens[1]) {
		return nil, ErrInvalidSwapPath
	}
	if param.TokenAmountIn.Amount == nil || param.TokenAmountIn.Amount.Sign() <= 0 {
		return nil, ErrZeroAmount
	}
	amount, overflow := uint256.FromBig(param.TokenAmountIn.Amount)
	if overflow {
		return nil, ErrOverflow
	}

	if isRedeem {
		var assets, out uint256.Int
		if err := s.redeemAssets(&assets, &out, amount); err != nil {
			return nil, err
		}
		var fee uint256.Int
		return &pool.CalcAmountOutResult{
			TokenAmountOut: &pool.TokenAmount{Token: tokenOut, Amount: out.ToBig()},
			Fee:            &pool.TokenAmount{Token: tokenOut, Amount: fee.Sub(&assets, &out).ToBig()},
			Gas:            redeemGasOf(s.Info.Address),
			SwapInfo:       SwapInfo{Shares: amount, Assets: &assets, AssetsOut: &out},
		}, nil
	}

	var shares uint256.Int
	if err := s.depositShares(&shares, amount); err != nil {
		return nil, err
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: tokenOut, Amount: shares.ToBig()},
		Fee:            &pool.TokenAmount{Token: tokenOut, Amount: bignumber.ZeroBI},
		Gas:            gasOf(s.Info.Address),
		SwapInfo:       SwapInfo{Shares: &shares},
	}, nil
}

func (s *PoolSimulator) isRedeem(tokenIn, tokenOut string) bool {
	return s.Redeem != nil && tokenIn == s.Info.Tokens[1] && tokenOut == s.Info.Tokens[0]
}

// UpdateBalance moves supply, totals and idle balance as deposit() / instantRedeem() do.
// MaxDeposit and MaxAmount are per call and do not move.
func (s *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	info, ok := params.SwapInfo.(SwapInfo)
	if !ok || info.Shares == nil {
		return
	}
	// Copy-on-write so clones sharing the old pointers are unaffected.
	if info.AssetsOut != nil {
		r := *s.Redeem
		r.Idle = new(uint256.Int).Sub(r.Idle, info.AssetsOut)
		s.Redeem = &r
		s.Supply = new(uint256.Int).Sub(s.Supply, info.Shares)
		s.Valuation = new(uint256.Int).Sub(s.Valuation, info.AssetsOut)
		// A fee not kept in the vault becomes collectable, so it leaves total assets too.
		leaving := info.Assets
		if r.KeepFee {
			leaving = info.AssetsOut
		}
		s.TotalAssets = new(uint256.Int).Sub(s.TotalAssets, leaving)
	} else {
		amount, _ := uint256.FromBig(params.TokenAmountIn.Amount)
		if s.Redeem != nil {
			r := *s.Redeem
			r.Idle = new(uint256.Int).Add(r.Idle, amount)
			s.Redeem = &r
		}
		s.Supply = new(uint256.Int).Add(s.Supply, info.Shares)
		s.Valuation = new(uint256.Int).Add(s.Valuation, amount)
		s.TotalAssets = new(uint256.Int).Add(s.TotalAssets, amount)
	}
	a, l := s.Reserves()
	s.Info.Reserves = []*big.Int{a.ToBig(), l.ToBig()}
}

// CloneState is shallow: UpdateBalance replaces fields wholesale and never writes through pointers.
func (s *PoolSimulator) CloneState() pool.IPoolSimulator {
	cloned := *s
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	return PoolMeta{BlockNumber: s.Info.BlockNumber, IsRedeem: s.isRedeem(tokenIn, tokenOut)}
}

func (s *PoolSimulator) CanSwapTo(token string) []string {
	if token == s.Info.Tokens[1] {
		return []string{s.Info.Tokens[0]}
	} else if s.Redeem != nil && token == s.Info.Tokens[0] {
		return []string{s.Info.Tokens[1]}
	}
	return []string{}
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if token == s.Info.Tokens[0] {
		return []string{s.Info.Tokens[1]}
	} else if s.Redeem != nil && token == s.Info.Tokens[1] {
		return []string{s.Info.Tokens[0]}
	}
	return []string{}
}

func gasOf(vault string) int64 {
	switch vault {
	case earnAUSDVault:
		return gasEarnAUSD
	case hlpeVault:
		return gasHLPe
	case sentUSDVault:
		return gasSentUSD
	case upXRPVault:
		return gasUpXRP
	case upUSDVault:
		return gasUpUSD
	case sentDUSDCVault:
		return gasSentDUSDC
	case sentCoreVault:
		return gasSentCore
	}
	return defaultGas
}

func redeemGasOf(vault string) int64 {
	switch vault {
	case upXRPVault:
		return gasRedeemUpXRP
	case upUSDVault:
		return gasRedeemUpUSD
	case sentDUSDCVault:
		return gasRedeemSentDUSDC
	case sentCoreVault:
		return gasRedeemSentCore
	}
	return defaultRedeemGas
}
