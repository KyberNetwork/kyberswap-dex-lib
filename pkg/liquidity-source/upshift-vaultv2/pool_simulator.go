package upshiftvaultv2

import (
	"math/big"
	"slices"
	"time"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// PoolSimulator models Tokenized Vault V2 deposit(asset, amount, receiver) of the reference asset and
// each whitelisted asset and, when Extra.Redeem is set, instantRedeem(shares, receiver), which pays
// the reference asset only. Tokens are [asset, LP token, other assets...].
type PoolSimulator struct {
	pool.Pool
	Extra
	StaleCheck bool // exported so msgpack keeps it
}

var _ = pool.RegisterFactory(DexType, NewPoolSimulator)

func NewPoolSimulator(params pool.FactoryParams) (*PoolSimulator, error) {
	entityPool := params.EntityPool
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	if extra.Supply == nil || extra.Valuation == nil || extra.TotalAssets == nil || extra.MaxDeposit == nil || extra.DepositCap == nil ||
		len(entityPool.Tokens) != 2+len(extra.Assets) ||
		slices.ContainsFunc(extra.Assets, func(a Asset) bool { return a.Rate == nil || a.Balance == nil }) ||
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
		Extra:      extra,
		StaleCheck: params.Opts.StaleCheck,
	}, nil
}

func (s *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	isRedeem := s.isRedeem(tokenIn, tokenOut)
	asset, ok := s.assetOf(tokenIn)
	if !isRedeem && (!ok || tokenOut != s.Info.Tokens[1]) {
		return nil, ErrInvalidSwapPath
	}
	if param.TokenAmountIn.Amount == nil || param.TokenAmountIn.Amount.Sign() <= 0 {
		return nil, ErrZeroAmount
	}
	amount, overflow := uint256.FromBig(param.TokenAmountIn.Amount)
	if overflow {
		return nil, ErrOverflow
	}

	var now int64
	if s.StaleCheck {
		now = time.Now().Unix()
	}
	if isRedeem {
		var assets, out uint256.Int
		if err := s.redeemAssets(&assets, &out, amount, now); err != nil {
			return nil, err
		}
		var fee uint256.Int
		_, held := s.assetGas()
		redeemGas := redeemGasOf(s.Info.Address) + held
		return &pool.CalcAmountOutResult{
			TokenAmountOut: &pool.TokenAmount{Token: tokenOut, Amount: out.ToBig()},
			Fee:            &pool.TokenAmount{Token: tokenOut, Amount: fee.Sub(&assets, &out).ToBig()},
			Gas:            redeemGas,
			SwapInfo:       SwapInfo{Shares: amount, Assets: &assets, AssetsOut: &out},
		}, nil
	}

	var shares, value uint256.Int
	if err := s.depositShares(&shares, &value, amount, asset, now); err != nil {
		return nil, err
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: tokenOut, Amount: shares.ToBig()},
		Fee:            &pool.TokenAmount{Token: tokenOut, Amount: bignumber.ZeroBI},
		Gas:            s.depositGas(asset),
		SwapInfo:       SwapInfo{Shares: &shares, Value: &value, Asset: asset},
	}, nil
}

// assetOf returns token's deposit asset index: 0 for the reference asset, 1-based in Extra.Assets.
func (s *PoolSimulator) assetOf(token string) (int, bool) {
	switch i := slices.Index(s.Info.Tokens, token); {
	case i == 0:
		return 0, true
	case i >= 2:
		return i - 1, true
	}
	return 0, false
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
		if info.Asset > 0 {
			s.Assets = slices.Clone(s.Assets)
			held := &s.Assets[info.Asset-1]
			amount, _ := uint256.FromBig(params.TokenAmountIn.Amount)
			held.Balance = new(uint256.Int).Add(held.Balance, amount)
		} else if s.Redeem != nil {
			r := *s.Redeem
			r.Idle = new(uint256.Int).Add(r.Idle, info.Value)
			s.Redeem = &r
		}
		s.Supply = new(uint256.Int).Add(s.Supply, info.Shares)
		s.Valuation = new(uint256.Int).Add(s.Valuation, info.Value)
		s.TotalAssets = new(uint256.Int).Add(s.TotalAssets, info.Value)
	}
	s.Info.Reserves = lo.Map(s.Reserves(), func(r uint256.Int, _ int) *big.Int { return r.ToBig() })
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
		return append([]string{s.Info.Tokens[0]}, s.Info.Tokens[2:]...)
	} else if s.Redeem != nil && token == s.Info.Tokens[0] {
		return []string{s.Info.Tokens[1]}
	}
	return []string{}
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if _, ok := s.assetOf(token); ok {
		return []string{s.Info.Tokens[1]}
	} else if s.Redeem != nil && token == s.Info.Tokens[1] {
		return []string{s.Info.Tokens[0]}
	}
	return []string{}
}

func (s *PoolSimulator) assetGas() (assetGas, int64) {
	g, ok := vaultAssetGas[s.Info.Address]
	if !ok {
		g = defaultAssetGas
	}
	var held int64
	for i := range s.Assets {
		if !s.Assets[i].Balance.IsZero() {
			held += g.held
		}
	}
	return g, held
}

func (s *PoolSimulator) depositGas(asset int) int64 {
	g, held := s.assetGas()
	switch {
	case asset == 0:
		return gasOf(s.Info.Address) + held
	case s.Assets[asset-1].Balance.IsZero():
		return gasOf(s.Info.Address) + held + g.cold
	default:
		return gasOf(s.Info.Address) + held + g.warm
	}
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
	case earnAUSDVault:
		return gasRedeemEarnAUSD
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
