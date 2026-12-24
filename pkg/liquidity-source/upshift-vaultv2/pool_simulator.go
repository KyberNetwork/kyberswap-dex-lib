package upshiftvaultv2

import (
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// PoolSimulator models Tokenized Vault V2 deposit(asset, amount, receiver) of the reference
// asset. Tokens are [asset, LP token]; deposit only.
type PoolSimulator struct {
	pool.Sim
	Extra
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}
	if extra.Supply == nil || extra.Valuation == nil || extra.TotalAssets == nil || extra.MaxDeposit == nil || extra.DepositCap == nil ||
		len(entityPool.Tokens) != 2 {
		return nil, ErrInvalidExtra
	}
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:   sim,
		Extra: extra,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	if tokenIn != s.Info.Tokens[0] || tokenOut != s.Info.Tokens[1] {
		return nil, ErrInvalidSwapPath
	}
	amount := &param.TokenAmountIn.Amount
	if amount.IsZero() {
		return nil, ErrZeroAmount
	}

	var shares uint256.Int
	if err := s.depositShares(&shares, amount); err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: shares},
		Gas:            gasOf(s.Info.Address),
		SwapInfo:       SwapInfo{Shares: &shares},
	}, nil
}

// UpdateBalance mints the shares and adds the deposit to the valuation, as deposit() does.
// MaxDeposit is per call and does not move.
func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	info, ok := params.SwapInfo.(SwapInfo)
	if !ok || info.Shares == nil {
		return
	}
	amount := &params.TokenAmountIn.Amount
	// Copy-on-write so clones sharing the old pointers are unaffected.
	s.Supply = new(uint256.Int).Add(s.Supply, info.Shares)
	s.Valuation = new(uint256.Int).Add(s.Valuation, amount)
	s.TotalAssets = new(uint256.Int).Add(s.TotalAssets, amount)
	a, l := s.Reserves()
	s.Info.Reserves = []uint256.Int{a, l}
}

// CloneState is shallow: UpdateBalance replaces fields wholesale and never writes through pointers.
func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMeta{BlockNumber: s.Info.BlockNumber}
}

func (s *PoolSimulator) CanSwapTo(token string) []string {
	if token == s.Info.Tokens[1] {
		return []string{s.Info.Tokens[0]}
	}
	return []string{}
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	if token == s.Info.Tokens[0] {
		return []string{s.Info.Tokens[1]}
	}
	return []string{}
}

func gasOf(vault string) int64 {
	switch vault {
	case earnAUSDVault:
		return gasEarnAUSD
	case hlpeVault:
		return gasHLPe
	}
	return defaultGas
}
