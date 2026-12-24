package lido

import (
	"strings"

	"github.com/samber/lo"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	// extra fields
	StEthPerToken  *uint256.Int
	TokensPerStEth *uint256.Int
	LpToken        string
	gas            Gas
}

type Gas struct {
	Wrap   int64
	Unwrap int64
}

var _ = pool.RegisterFactory0(DexTypeLido, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(entityPool.Address)
	sim.Info.Tokens = lo.Map(entityPool.Tokens, func(t *entity.PoolToken, _ int) string { return t.Address })

	var staticExtra StaticExtra
	err = json.Unmarshal([]byte(entityPool.StaticExtra), &staticExtra)
	if err != nil {
		return nil, err
	}

	var extraStr Extra
	err = json.Unmarshal([]byte(entityPool.Extra), &extraStr)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:            sim,
		StEthPerToken:  extraStr.StEthPerToken,
		TokensPerStEth: extraStr.TokensPerStEth,
		LpToken:        staticExtra.LpToken,
		gas:            DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	rate, gas := p.StEthPerToken, p.gas.Unwrap
	if strings.EqualFold(tokenOut, p.LpToken) {
		rate, gas = p.TokensPerStEth, p.gas.Wrap
	}

	var amountOut uint256.Int
	if _, overflow := amountOut.MulDivOverflow(&tokenAmountIn.Amount, rate, big256.BONE); overflow {
		return nil, number.ErrOverflow
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: amountOut},
		Gas:            gas,
	}, nil
}

func (p *PoolSimulator) UpdateState(pool.UpdateStateParams) {}

func (p *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return pool.MetaInfo{BlockNumber: p.Info.BlockNumber}
}
