package polmatic

import (
	"errors"

	"github.com/samber/lo"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

var (
	ErrInsufficientLiquidity = errors.New("insufficient liquidity")
)

type (
	PoolSimulator struct {
		pool.Sim
		gas Gas
	}

	Gas struct {
		Migrate   int64
		Unmigrate int64
	}

	SwapInfo struct {
		// IsMigrate is true when tokenIn is Matic
		IsMigrate bool `json:"isMigrate"`
	}
)

var _ = pool.RegisterFactory0(DexTypePolMatic, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	return &PoolSimulator{
		Sim: sim,
		gas: defaultGas,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(
	param pool.CalcAmtOutParams,

) (*pool.CalcAmtOutResult, error) {
	var (
		isMigrate     bool
		gas           int64
		tokenAmountIn = param.TokenAmountIn
		tokenOut      = param.TokenOut
	)
	if tokenAmountIn.Token == s.Info.Tokens[0] {
		if tokenAmountIn.Amount.Gt(&s.Info.Reserves[1]) {
			return nil, ErrInsufficientLiquidity
		}

		isMigrate = true
		gas = s.gas.Migrate
	} else {
		if tokenAmountIn.Amount.Gt(&s.Info.Reserves[0]) {
			return nil, ErrInsufficientLiquidity
		}

		isMigrate = false
		gas = s.gas.Unmigrate
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: tokenAmountIn.Amount},
		Gas:            gas,
		SwapInfo:       SwapInfo{IsMigrate: isMigrate},
	}, nil
}

func (s *PoolSimulator) UpdateState(pool.UpdateStateParams) {}

func (s *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (s *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	return pool.MetaInfo{BlockNumber: s.Info.BlockNumber}
}
