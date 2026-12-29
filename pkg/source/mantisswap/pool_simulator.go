package mantisswap

import (
	"fmt"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim
	state *PoolState
	gas   Gas
}

var _ = pool.RegisterFactory0(DexTypeMantisSwap, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	var tokens = make([]string, 0, len(entityPool.Tokens))
	for _, token := range entityPool.Tokens {
		tokens = append(tokens, token.Address)
	}

	return &PoolSimulator{
		Sim: pool.Sim{Info: pool.SimInfo{
			Address:     entityPool.Address,
			Exchange:    entityPool.Exchange,
			Type:        entityPool.Type,
			Tokens:      tokens,
			BlockNumber: entityPool.BlockNumber,
		}},
		state: &PoolState{
			Paused:      extra.Paused,
			SwapAllowed: extra.SwapAllowed,
			BaseFee:     extra.BaseFee,
			LpRatio:     extra.LpRatio,
			SlippageA:   extra.SlippageA,
			SlippageN:   extra.SlippageN,
			SlippageK:   extra.SlippageK,
			LPs:         extra.LPs,
		},
		gas: DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	tokenInIndex := p.GetTokenIndex(tokenAmountIn.Token)
	tokenOutIndex := p.GetTokenIndex(tokenOut)

	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, fmt.Errorf("tokenInIndex %v or tokenOutIndex %v is not correct",
			tokenInIndex, tokenOutIndex)
	}

	newState, err := p.deepCopy(p.state)
	if err != nil {
		return nil, err
	}
	amountOut, err := GetAmountOut(tokenAmountIn.Token, tokenOut, &tokenAmountIn.Amount, newState)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            p.gas.Swap,
		SwapInfo: swapInfo{
			lps: newState.LPs,
		},
	}, nil
}

// CloneState is unimplemented.
func (p *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	newState, ok := params.SwapInfo.(swapInfo)
	if !ok {
		logger.Warn("failed to UpdateState for MantisSwap pool, wrong swapInfo type")
	}
	p.state.LPs = newState.lps
}

func (p *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	return pool.MetaInfo{BlockNumber: p.Info.BlockNumber}
}

func (p *PoolSimulator) deepCopy(state *PoolState) (*PoolState, error) {
	stateBytes, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}

	var newState PoolState
	if err := json.Unmarshal(stateBytes, &newState); err != nil {
		return nil, err
	}

	return &newState, nil
}
