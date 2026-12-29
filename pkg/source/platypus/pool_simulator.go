package platypus

import (
	"fmt"
	"maps"
	"strings"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

type (
	PoolSimulator struct {
		pool.Sim

		C1             *uint256.Int
		RetentionRatio *uint256.Int
		SlippageParamK *uint256.Int
		SlippageParamN *uint256.Int
		XThreshold     *uint256.Int
		HaircutRate    *uint256.Int
		SAvaxRate      *uint256.Int
		AssetByToken   map[string]Asset
		ChainID        valueobject.ChainID
		gas            Gas
	}
)

var _ = pool.RegisterFactory1(DexTypePlatypus, NewPoolSimulator)
var _ = pool.RegisterFactory1(PoolTypePlatypusBase, NewPoolSimulator)
var _ = pool.RegisterFactory1(PoolTypePlatypusAvax, NewPoolSimulator)
var _ = pool.RegisterFactory1(PoolTypePlatypusPure, NewPoolSimulator)

func NewPoolSimulator(entityPool entity.Pool, chainID valueobject.ChainID) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
		return nil, err
	}

	if extra.Paused {
		return nil, ErrPoolPaused
	}

	tokens := make([]string, 0, len(entityPool.Tokens))
	for _, modelPoolToken := range entityPool.Tokens {
		tokens = append(tokens, modelPoolToken.Address)
	}

	info := pool.SimInfo{
		Address:     entityPool.Address,
		Exchange:    entityPool.Exchange,
		Type:        entityPool.Type,
		Tokens:      tokens,
		BlockNumber: entityPool.BlockNumber,
	}

	return &PoolSimulator{
		Sim:            pool.Sim{Info: info},
		C1:             extra.C1,
		RetentionRatio: extra.RetentionRatio,
		SlippageParamK: extra.SlippageParamK,
		SlippageParamN: extra.SlippageParamN,
		XThreshold:     extra.XThreshold,
		HaircutRate:    extra.HaircutRate,
		AssetByToken:   extra.AssetByToken,
		SAvaxRate:      extra.SAvaxRate,
		ChainID:        chainID,
		gas:            DefaultGas,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn := param.TokenAmountIn
	tokenOut := param.TokenOut
	if tokenAmountIn.Token == tokenOut {
		return nil, ErrSameAddress
	}

	if tokenAmountIn.Amount.IsZero() {
		return nil, ErrZeroFromAmount
	}

	fromAsset, err := p._assetOf(tokenAmountIn.Token)
	if err != nil {
		return nil, err
	}

	toAsset, err := p._assetOf(tokenOut)
	if err != nil {
		return nil, err
	}

	if fromAsset.AggregateAccount != toAsset.AggregateAccount {
		return nil, ErrDiffAggAcc
	}

	actualToAmount, hairCut, err := p._quoteFrom(fromAsset, toAsset, &tokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *actualToAmount},
		SwapInfo:       SwapInfo{haircut: *hairCut},
		Gas:            p.gas.Swap,
	}, nil
}

// CloneState copies the asset map: UpdateState stores new Asset values into it, and every number it holds is
// replaced, never changed in place.
func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.AssetByToken = maps.Clone(p.AssetByToken)
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	fromAsset, err := p._assetOf(params.TokenAmountIn.Token)
	if err != nil {
		return
	}

	toAsset, err := p._assetOf(params.TokenAmountOut.Token)
	if err != nil {
		return
	}

	swapInfo, _ := params.SwapInfo.(SwapInfo)
	fromAsset.addCash(&params.TokenAmountIn.Amount)
	toAsset.removeCash(&params.TokenAmountOut.Amount)
	// the contract reverts the swap if retentionRatio is above WAD: add no dividend then
	if !p.RetentionRatio.Gt(WAD) {
		toAsset.addLiability(_dividend(&swapInfo.haircut, p.RetentionRatio))
	}

	p.AssetByToken[params.TokenAmountIn.Token] = fromAsset
	p.AssetByToken[params.TokenAmountOut.Token] = toAsset
}

func (p *PoolSimulator) GetMetaInfo(
	tokenIn string,
	tokenOut string,
) any {
	return pool.MetaInfo{BlockNumber: p.Info.BlockNumber}
}

// _quoteFrom quotes the actual amount user would receive in a swap, taking in account slippage and haircut
// https://github.com/platypus-finance/core/blob/ce7a98d5a12aa54d3f9b31777b6dde8f1f771318/contracts/pool/Pool.sol#L790
func (p *PoolSimulator) _quoteFrom(
	fromAsset Asset,
	toAsset Asset,
	fromAmount *uint256.Int,
) (actualToAmount, haircut *uint256.Int, err error) {
	defer func() {
		if r := recover(); r != nil {
			actualToAmount, haircut, err = nil, nil, fmt.Errorf("quote failed: %v", r)
		}
	}()

	idealToAmount, err := p._quoteIdealToAmount(fromAsset, toAsset, fromAmount)
	if err != nil {
		return nil, nil, err
	}

	if toAsset.Cash.Lt(idealToAmount) {
		return nil, nil, ErrInsufficientCash
	}

	slippageFrom, err := _slippage(
		p.SlippageParamK,
		p.SlippageParamN,
		p.C1,
		p.XThreshold,
		fromAsset.Cash,
		fromAsset.Liability,
		fromAmount,
		true,
	)
	if err != nil {
		return nil, nil, err
	}

	slippageTo, err := _slippage(
		p.SlippageParamK,
		p.SlippageParamN,
		p.C1,
		p.XThreshold,
		toAsset.Cash,
		toAsset.Liability,
		idealToAmount,
		false,
	)
	if err != nil {
		return nil, nil, err
	}

	swappingSlippage := _swappingSlippage(slippageFrom, slippageTo)
	toAmount := wmul(idealToAmount, swappingSlippage)
	haircut = _haircut(toAmount, p.HaircutRate)
	actualToAmount = sub(toAmount, haircut)

	return actualToAmount, haircut, nil
}

// _quoteIdealToAmount quotes the ideal amount in case of swap
// https://github.com/platypus-finance/core/blob/ce7a98d5a12aa54d3f9b31777b6dde8f1f771318/contracts/pool/Pool.sol#L832
func (p *PoolSimulator) _quoteIdealToAmount(
	fromAsset Asset,
	toAsset Asset,
	fromAmount *uint256.Int,
) (*uint256.Int, error) {
	if p.Info.Type == PoolTypePlatypusAvax {
		return p._quoteIdealToAmountSAvax(fromAsset, toAsset, fromAmount)
	}

	amount := mul(fromAmount, big256.TenPow(toAsset.Decimals))
	return amount.Div(amount, big256.TenPow(fromAsset.Decimals)), nil
}

// _quoteIdealToAmountSAvax quotes the ideal amount in case of swap for sAvax pool
// https://github.com/platypus-finance/core/blob/ce7a98d5a12aa54d3f9b31777b6dde8f1f771318/contracts/pool/PoolSAvax.sol#L939
func (p *PoolSimulator) _quoteIdealToAmountSAvax(
	fromAsset Asset,
	toAsset Asset,
	fromAmount *uint256.Int,
) (*uint256.Int, error) {
	native, ok := valueobject.WrappedNativeMap[p.ChainID]
	if !ok {
		return nil, ErrWrappedNativeNotFound
	}

	fromToken := fromAsset.UnderlyingToken
	toToken := toAsset.UnderlyingToken

	if strings.EqualFold(toToken, native) {
		if p.SAvaxRate == nil {
			return nil, ErrDivisionByZero
		}
		return wmul(fromAmount, p.SAvaxRate), nil
	}

	if strings.EqualFold(fromToken, native) {
		return wdiv(fromAmount, p.SAvaxRate)
	}

	return nil, ErrUnsupportedSwap
}

// _assetOf gets Asset corresponding to ERC20 token. Returns error if asset does not exist in Pool.
// https://github.com/platypus-finance/core/blob/ce7a98d5a12aa54d3f9b31777b6dde8f1f771318/contracts/pool/Pool.sol#L469
func (p *PoolSimulator) _assetOf(
	token string,
) (Asset, error) {
	asset, ok := p.AssetByToken[token]
	if !ok {
		return Asset{}, ErrAssetNotExist
	}

	return asset, nil
}
