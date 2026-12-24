package miromigrator

import (
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	PoolExtra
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

	return &PoolSimulator{
		Sim:       sim,
		PoolExtra: extra,
	}, nil
}

func (s *PoolSimulator) CanSwapFrom(address string) []string {
	vlrTokenId := len(s.Info.Tokens) - 1
	if s.GetTokenIndex(address) == vlrTokenId {
		return []string{}
	}

	return []string{s.Info.Tokens[vlrTokenId]}
}

func (s *PoolSimulator) CanSwapTo(address string) []string {
	vlrTokenId := len(s.Info.Tokens) - 1
	if s.GetTokenIndex(address) == vlrTokenId {
		return s.Info.Tokens[:vlrTokenId]
	}

	return []string{}
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if s.Paused {
		return nil, ErrMigrationIsPaused
	}

	indexIn := s.GetTokenIndex(params.TokenAmountIn.Token)
	indexOut := s.GetTokenIndex(params.TokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: params.TokenOut, Amount: params.TokenAmountIn.Amount},
		Gas:            int64(defaultGas),
		SwapInfo: &SwapInfo{
			IsDeposit: indexIn == 0, // if tokenIn is PSP then it is deposit
		},
	}, nil
}

func (s *PoolSimulator) UpdateState(_ pool.UpdateStateParams) {}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	return p
}

func (s *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return PoolMeta{
		BlockNumber: s.Info.BlockNumber,
	}
}
