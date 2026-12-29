package makerpsm

import (
	"strings"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim

	PSM PSM

	gas Gas
}

var _ = pool.RegisterFactory0(DexTypeMakerPSM, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	tokens := make([]string, 0, len(entityPool.Tokens))
	var gemDecimals uint8
	for _, poolToken := range entityPool.Tokens {
		if !strings.EqualFold(poolToken.Address, DAIAddress) {
			gemDecimals = poolToken.Decimals
		}

		tokens = append(tokens, poolToken.Address)
	}

	// no reserves: they are unused, and the tracker can persist a negative one
	info := pool.SimInfo{
		Address:     entityPool.Address,
		Exchange:    entityPool.Exchange,
		Type:        entityPool.Type,
		Tokens:      tokens,
		BlockNumber: entityPool.BlockNumber,
	}

	psm := extra.PSM
	psm.To18ConversionFactor = big256.TenPow(18 - gemDecimals)

	return &PoolSimulator{
		Sim: pool.Sim{Info: info},
		PSM: psm,
		gas: DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	if strings.EqualFold(tokenAmountIn.Token, DAIAddress) {
		daiAmt, err := p.PSM.buyGem(&tokenAmountIn.Amount)
		if err != nil {
			return nil, err
		}
		return &pool.CalcAmtOutResult{
			TokenAmountOut: &pool.TokenAmt{
				Token:  tokenOut,
				Amount: *daiAmt,
			},
			Gas: p.gas.BuyGem,
		}, nil

	}

	gemAmt, err := p.PSM.sellGem(&tokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{
			Token:  tokenOut,
			Amount: *gemAmt,
		},
		Gas: p.gas.SellGem,
	}, nil
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	input, output := params.TokenAmountIn, params.TokenAmountOut
	if strings.EqualFold(input.Token, DAIAddress) {
		p.PSM.updateBalanceBuyingGem(&input.Amount)
		return
	}

	p.PSM.updateBalanceSellingGem(&output.Amount)
}

func (p *PoolSimulator) CloneState() pool.IPoolSim { return nil }

func (p *PoolSimulator) GetMetaInfo(_ string, _ string) any {
	return pool.MetaInfo{BlockNumber: p.Info.BlockNumber}
}
