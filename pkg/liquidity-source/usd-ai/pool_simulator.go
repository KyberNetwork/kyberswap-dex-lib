package usd_ai

import (
	"fmt"
	"strings"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type PoolSimulator struct {
	pool.Sim
	scaleFactor       *uint256.Int // 10^(18 - baseTokenDecimals)
	baseTokenDecimals uint8
	gas               int64
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	usdaiDecimals := entityPool.Tokens[0].Decimals
	baseTokenDecimals := entityPool.Tokens[1].Decimals

	scaleFactor := big256.TenPow(int(usdaiDecimals) - int(baseTokenDecimals))

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(sim.Info.Address)

	return &PoolSimulator{
		Sim:               sim,
		scaleFactor:       scaleFactor,
		baseTokenDecimals: baseTokenDecimals,
		gas:               DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut

	tokenInIndex := p.GetTokenIndex(tokenAmountIn.Token)
	tokenOutIndex := p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, fmt.Errorf("usd-ai: invalid token in/out")
	}

	amountIn := &tokenAmountIn.Amount
	if amountIn.IsZero() {
		return nil, fmt.Errorf("usd-ai: invalid amount in")
	}

	var amountOut *uint256.Int
	if tokenInIndex == 1 {
		amountOut = new(uint256.Int).Mul(amountIn, p.scaleFactor)
	} else {
		amountOut = new(uint256.Int).Div(amountIn, p.scaleFactor)
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  tokenOut,
			Amount: *amountOut,
		},
		Gas: p.gas,
	}, nil
}

// CloneState returns nil: cloning is unsupported.
func (p *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (p *PoolSimulator) UpdateState(_ pool.UpdateStateParams) {}

func (p *PoolSimulator) GetMetaInfo(tokenIn, _ string) any {
	tokenInIndex := p.GetTokenIndex(tokenIn)

	isDeposit := tokenInIndex == 1

	return MetaInfo{
		IsDeposit:         isDeposit,
		BaseTokenDecimals: p.baseTokenDecimals,
		BlockNumber:       p.Info.BlockNumber,
	}
}
