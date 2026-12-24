package unibtc

import (
	"slices"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim

	Tokens []*entity.PoolToken
	extra  PoolExtra
	gas    Gas
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra PoolExtra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim:    sim,
		Tokens: entity.ClonePoolTokens(entityPool.Tokens),
		extra:  extra,
		gas:    defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	idIn, idOut := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut)
	if idIn < 0 || idIn == len(s.Tokens)-1 || idOut != len(s.Tokens)-1 {
		return nil, ErrUnsupportedSwap
	}

	if s.extra.Paused || s.extra.TokensPaused[idIn] || !s.extra.TokensAllowed[idIn] {
		return nil, ErrUnsupportedToken
	}

	amountIn := &params.TokenAmountIn.Amount
	if s.extra.TokenUsedCaps[idIn] == nil {
		return nil, ErrInsufficientCap
	}
	var capLeft uint256.Int
	if _, underflow := capLeft.SubOverflow(s.extra.Caps[idIn], s.extra.TokenUsedCaps[idIn]); underflow ||
		!amountIn.Lt(&capLeft) {
		return nil, ErrInsufficientCap
	}

	var uniBTCAmt uint256.Int
	switch s.Tokens[idIn].Decimals {
	case 8:
		uniBTCAmt = *amountIn
	case 18:
		if s.extra.ExchangeRateBase.IsZero() {
			return nil, number.ErrDivByZero
		}
		uniBTCAmt.Div(amountIn, s.extra.ExchangeRateBase)
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: uniBTCAmt},
		Gas:            s.gas.Mint,
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	idIn := s.GetTokenIndex(params.TokenAmountIn.Token)
	s.extra.TokenUsedCaps[idIn] = new(uint256.Int).Add(s.extra.TokenUsedCaps[idIn], &params.TokenAmountIn.Amount)
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.extra.TokenUsedCaps = slices.Clone(s.extra.TokenUsedCaps)
	return &cloned
}

func (s *PoolSimulator) CanSwapTo(token string) []string {
	return s.CanSwapFrom(token)
}

func (s *PoolSimulator) CanSwapFrom(token string) []string {
	id := s.GetTokenIndex(token)
	if id < 0 {
		return []string{}
	}
	if id == len(s.Tokens)-1 {
		return s.Info.Tokens[:len(s.Tokens)-1]
	}

	return []string{s.Tokens[len(s.Tokens)-1].Address}
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
	}
}
