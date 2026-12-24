package v3

import (
	"fmt"

	"github.com/goccy/go-json"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	extra Extra
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:   sim,
		extra: extra,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	indexIn, indexOut := s.GetTokenIndex(param.TokenAmountIn.Token), s.GetTokenIndex(param.TokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, fmt.Errorf("invalid token")
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: param.TokenOut, Amount: param.TokenAmountIn.Amount},
		Gas:            lo.Ternary(indexIn == 1, supplyGas, withdrawGas),
	}, nil
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) CanSwapFrom(address string) []string {
	if s.GetTokenIndex(address) == 0 {
		return lo.Ternary(s.extra.IsWithdrawPaused, []string{}, []string{s.Info.Tokens[1]})
	}

	return lo.Ternary(s.extra.IsSupplyPaused, []string{}, []string{s.Info.Tokens[0]})
}

func (s *PoolSimulator) CanSwapTo(address string) []string {
	if s.GetTokenIndex(address) == 0 {
		return lo.Ternary(s.extra.IsSupplyPaused, []string{}, []string{s.Info.Tokens[1]})
	}

	return lo.Ternary(s.extra.IsWithdrawPaused, []string{}, []string{s.Info.Tokens[0]})
}

func (s *PoolSimulator) CloneState() pool.IPoolSim { return s }

func (s *PoolSimulator) UpdateState(_ pool.UpdateStateParams) {}
