package uniswapv4

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
)

// The executor runs a V4 swap with forceSettleBefore: it pays the input into the PoolManager first,
// swaps what settle credited, and has take pay the output out. A token's transfer tax therefore
// cuts the input before the swap (sell tax) and the output after it (buy tax), around the whole of
// the pool's own math, hooks included: tokentax's pricing around calcAmountOut and calcAmountIn.
// Consecutive V4 hops run in one batch, where a token between two of them never moves as an ERC-20:
// each hop's tax on it is then charged though not paid, which under-quotes such a route, never
// over-quotes it.

// CalcAmountOut quotes amountIn, net of a sell tax, through the pool, and the output net of a buy tax.
func (p *PoolSimulator) CalcAmountOut(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if !p.taxHandler.Taxes(param.TokenAmountIn.Token, param.TokenOut) {
		return p.calcAmountOut(param)
	}
	res, taxed, err := tokentax.CalcAmountOut(p.taxHandler, param, p.calcAmountOut)
	if err != nil || taxed.EffectiveAmountIn == nil {
		return res, err
	}
	swapInfo, ok := res.SwapInfo.(SwapInfo)
	if !ok {
		return nil, ErrInvalidAmountOut
	}
	swapInfo.EffectiveAmountIn, swapInfo.GrossAmountOut = taxed.EffectiveAmountIn, taxed.GrossAmountOut
	res.SwapInfo = swapInfo
	return res, nil
}

// CalcAmountIn is the inverse of CalcAmountOut: the output grossed up for a buy tax goes through the
// pool's exact-out quote, and the input it needs is grossed up for a sell tax.
func (p *PoolSimulator) CalcAmountIn(param pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	if !p.taxHandler.Taxes(param.TokenIn, param.TokenAmountOut.Token) {
		return p.calcAmountIn(param)
	}
	res, taxed, err := tokentax.CalcAmountIn(p.taxHandler, param, p.calcAmountIn)
	if err != nil || taxed.EffectiveAmountIn == nil {
		return res, err
	}
	swapInfo, ok := res.SwapInfo.(SwapInfo)
	if !ok {
		return nil, ErrInvalidAmountIn
	}
	swapInfo.EffectiveAmountIn, swapInfo.GrossAmountOut = taxed.EffectiveAmountIn, taxed.GrossAmountOut
	res.SwapInfo = swapInfo
	return res, nil
}
