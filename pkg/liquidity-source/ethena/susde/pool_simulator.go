package susde

import (
	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type (
	PoolSimulator struct {
		pool.Sim

		totalAssets *uint256.Int
		totalSupply *uint256.Int
	}

	Gas struct {
		Deposit int64
	}

	PoolMetaInfo struct {
		BlockNumber uint64 `json:"blockNumber"`
	}
)

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	if len(sim.Info.Tokens) != 2 {
		return nil, ErrInvalidToken
	}

	totalAssets, totalSupply := sim.Info.Reserves[0].Clone(), sim.Info.Reserves[1].Clone()

	return &PoolSimulator{
		Sim:         sim,
		totalAssets: totalAssets,
		totalSupply: totalSupply,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := params.TokenAmountIn, params.TokenOut

	if err := s.validate(tokenAmountIn.Token, tokenOut); err != nil {
		return nil, err
	}

	// calculate shares
	shares, _ := new(uint256.Int).MulDivOverflow(
		&params.TokenAmountIn.Amount,
		new(uint256.Int).Add(s.totalSupply, number.Number_1),
		new(uint256.Int).Add(s.totalAssets, number.Number_1),
	)

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  tokenOut,
			Amount: *shares,
		},
		Gas: defaultGas.Deposit,
	}, nil
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	s.totalSupply.Add(s.totalSupply, &params.TokenAmountOut.Amount)
	s.totalAssets.Add(s.totalAssets, &params.TokenAmountIn.Amount)
}

func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return PoolMetaInfo{
		BlockNumber: s.Info.BlockNumber,
	}
}

func (s *PoolSimulator) validate(tokenIn string, tokenOut string) error {
	if tokenIn != s.Info.Tokens[0] || tokenOut != s.Info.Tokens[1] {
		return ErrInvalidToken
	}

	return nil
}
