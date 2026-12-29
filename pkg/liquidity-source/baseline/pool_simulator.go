package baseline

import (
	"slices"
	"strings"

	"github.com/KyberNetwork/int256"
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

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
	if len(entityPool.Extra) > 0 {
		if err := json.Unmarshal([]byte(entityPool.Extra), &extra); err != nil {
			return nil, err
		}
	}

	sim, err := pool.SimFromEntity(entityPool)
	if err != nil {
		return nil, err
	}
	sim.Info.Address = strings.ToLower(sim.Info.Address)

	return &PoolSimulator{
		Sim:   sim,
		extra: extra,
	}, nil
}

func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := param.TokenAmountIn, param.TokenOut

	tokenInIndex := p.GetTokenIndex(tokenAmountIn.Token)
	tokenOutIndex := p.GetTokenIndex(tokenOut)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, ErrInvalidToken
	}
	if tokenAmountIn.Amount.IsZero() {
		return nil, ErrInvalidAmountIn
	}

	isBuy, err := swapDirection(tokenInIndex, tokenOutIndex)
	if err != nil {
		return nil, err
	}

	quote, err := p.quoteAmountOut(isBuy, &tokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}
	amountOut := quote.AmountOut
	if amountOut.IsZero() {
		return nil, ErrNoRate
	}
	if limit := p.effectiveReserveLimit(tokenOutIndex); amountOut.Gt(&limit) {
		return nil, ErrInvalidAmountOut
	}

	swapInfo := SwapInfo{
		RelayAddress: p.extra.RelayAddress,
		BToken:       p.Info.Address,
		IsBuy:        isBuy,
		State:        quote.State,
	}
	if isBuy {
		swapInfo.AmountOut = amountOut.Dec()
	}
	if quote.ReserveDelta != nil {
		swapInfo.ReserveDelta = (*int256.Int)(quote.ReserveDelta).Dec()
	}
	if quote.Fee != nil {
		swapInfo.Fee = quote.Fee.Dec()
	}

	result := &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		SwapInfo:       swapInfo,
		Gas:            defaultGas,
	}
	if isBuy && quote.ReserveDelta != nil {
		var actualCost uint256.Int
		actualCost.Abs(quote.ReserveDelta)
		if tokenAmountIn.Amount.Gt(&actualCost) {
			remaining := &pool.TokenAmt{Token: tokenAmountIn.Token}
			remaining.Amount.Sub(&tokenAmountIn.Amount, &actualCost) // checked above
			result.RemainingTokenAmountIn = remaining
		}
	}
	return result, nil
}

func (p *PoolSimulator) effectiveReserveLimit(tokenIndex int) (limit uint256.Int) {
	if tokenIndex != 0 || p.extra.QuoteState == nil {
		return p.Info.Reserves[tokenIndex]
	}

	state := p.extra.QuoteState
	limit = *val(state.TotalReserves)
	if state.SettlePendingSurplus && state.PendingSurplus != nil {
		if bufferThreshold := surplusThreshold(state); val(state.TotalBTokens).Lt(&bufferThreshold) {
			limit.Add(&limit, state.PendingSurplus)
		}
	}
	return limit
}

func (p *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	tokenAmountOut, tokenIn := param.TokenAmountOut, param.TokenIn

	tokenInIndex := p.GetTokenIndex(tokenIn)
	tokenOutIndex := p.GetTokenIndex(tokenAmountOut.Token)
	if tokenInIndex < 0 || tokenOutIndex < 0 {
		return nil, ErrInvalidToken
	}
	if tokenAmountOut.Amount.IsZero() {
		return nil, ErrInvalidAmountOut
	}

	isBuy, err := swapDirection(tokenInIndex, tokenOutIndex)
	if err != nil {
		return nil, err
	}

	quote, err := p.quoteAmountIn(isBuy, &tokenAmountOut.Amount)
	if err != nil {
		return nil, err
	}
	amountIn := quote.AmountOut
	if amountIn.IsZero() {
		return nil, ErrNoRate
	}

	swapInfo := SwapInfo{
		RelayAddress: p.extra.RelayAddress,
		BToken:       p.Info.Address,
		IsBuy:        isBuy,
		State:        quote.State,
	}
	if isBuy {
		swapInfo.AmountOut = tokenAmountOut.Amount.Dec()
	}
	if quote.ReserveDelta != nil {
		swapInfo.ReserveDelta = (*int256.Int)(quote.ReserveDelta).Dec()
	}
	if quote.Fee != nil {
		swapInfo.Fee = quote.Fee.Dec()
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: tokenIn, Amount: *amountIn},
		SwapInfo:      swapInfo,
		Gas:           defaultGas,
	}, nil
}

func (p *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *p
	cloned.Info.Reserves = slices.Clone(p.Info.Reserves)
	cloned.extra.QuoteState = cloneQuoteState(p.extra.QuoteState)
	return &cloned
}

func (p *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	tokenAmtIn, tokenAmtOut := params.TokenAmountIn, params.TokenAmountOut
	inIndex := p.GetTokenIndex(tokenAmtIn.Token)
	outIndex := p.GetTokenIndex(tokenAmtOut.Token)
	p.Info.Reserves = slices.Clone(p.Info.Reserves)
	p.Info.Reserves[inIndex].Add(&p.Info.Reserves[inIndex], &tokenAmtIn.Amount)
	out := &p.Info.Reserves[outIndex]
	if _, underflow := out.SubOverflow(out, &tokenAmtOut.Amount); underflow {
		out.Clear()
	}

	if swapInfo, ok := params.SwapInfo.(SwapInfo); ok && swapInfo.State != nil {
		p.extra.QuoteState = cloneQuoteState(swapInfo.State)
		p.Info.Reserves[0] = *val(swapInfo.State.TotalReserves)
		p.Info.Reserves[1] = *val(swapInfo.State.TotalBTokens)
	}
}

func (p *PoolSimulator) GetMetaInfo(tokenIn, tokenOut string) any {
	tokenInIndex := p.GetTokenIndex(tokenIn)
	tokenOutIndex := p.GetTokenIndex(tokenOut)
	isBuy, _ := swapDirection(tokenInIndex, tokenOutIndex)

	return PoolMeta{
		Pool:        p.extra.RelayAddress,
		IsBuyBase:   isBuy,
		BlockNumber: p.Info.BlockNumber,
	}
}

func swapDirection(tokenInIndex, tokenOutIndex int) (bool, error) {
	// Token[0] = reserve, Token[1] = bToken.
	switch {
	case tokenInIndex == 0 && tokenOutIndex == 1:
		return true, nil
	case tokenInIndex == 1 && tokenOutIndex == 0:
		return false, nil
	default:
		return false, ErrInvalidToken
	}
}
