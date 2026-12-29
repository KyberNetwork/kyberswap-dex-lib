package wombatmain

import (
	"fmt"
	"maps"

	"github.com/KyberNetwork/logger"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/wombat"
)

type PoolSimulator struct {
	pool.Sim
	paused        bool
	haircutRate   *uint256.Int
	ampFactor     *uint256.Int
	startCovRatio *uint256.Int
	endCovRatio   *uint256.Int
	assets        map[string]wombat.Asset
	gas           wombat.Gas
}

type wombatSwapInfo struct {
	newFromAssetCash uint256.Int
	newToAssetCash   uint256.Int
}

var _ = pool.RegisterFactory0(wombat.PoolTypeWombatMain, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool) (*PoolSimulator, error) {
	var extra wombat.Extra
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
			Type:        entityPool.Type,
			Exchange:    entityPool.Exchange,
			Tokens:      tokens,
			BlockNumber: entityPool.BlockNumber,
		}},
		paused:        extra.Paused,
		haircutRate:   extra.HaircutRate,
		ampFactor:     extra.AmpFactor,
		startCovRatio: extra.StartCovRatio,
		endCovRatio:   extra.EndCovRatio,
		assets:        extra.AssetMap,
		gas:           DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	tokenInIndex := p.GetTokenIndex(tokenAmountIn.Token)
	tokenOutIndex := p.GetTokenIndex(tokenOut)

	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, fmt.Errorf("tokenInIndex %v or tokenOutIndex %v is not correct", tokenInIndex, tokenOutIndex)
	}

	amountOut, _, newFromAssetCash, newToAssetCash, err := Swap(
		tokenAmountIn.Token, tokenOut, &tokenAmountIn.Amount,
		p.paused, p.haircutRate, p.ampFactor, p.startCovRatio, p.endCovRatio,
		p.assets,
	)

	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		Gas:            p.gas.Swap,
		SwapInfo: wombatSwapInfo{
			newFromAssetCash: *newFromAssetCash,
			newToAssetCash:   *newToAssetCash,
		},
	}, nil
}

// CloneState copies the asset map: UpdateState stores new Asset values into it, with new Cash values.
func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.assets = maps.Clone(p.assets)
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	swapInfo, ok := params.SwapInfo.(wombatSwapInfo)
	if !ok {
		logger.Warn("failed to UpdateState for wombat-main pool, wrong swapInfo type")
		return
	}

	fromAsset, toAsset := p.assets[params.TokenAmountIn.Token], p.assets[params.TokenAmountOut.Token]

	fromAsset.Cash = new(uint256.Int).Set(&swapInfo.newFromAssetCash)
	toAsset.Cash = new(uint256.Int).Set(&swapInfo.newToAssetCash)

	p.assets[params.TokenAmountIn.Token] = fromAsset
	p.assets[params.TokenAmountOut.Token] = toAsset
}

func (p *PoolSimulator) GetMetaInfo(tokenIn string, tokenOut string) any {
	return pool.MetaInfo{BlockNumber: p.Info.BlockNumber}
}
