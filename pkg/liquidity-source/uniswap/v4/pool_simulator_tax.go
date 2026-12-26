package uniswapv4

import (
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/tokentax"
)

// The executor runs a V4 swap with forceSettleBefore: it pays the input into the PoolManager first,
// swaps what settle credited, and has take pay the output out. A token's transfer tax therefore
// cuts the input before the swap (sell tax) and the output after it (buy tax), around the whole of
// the pool's own math, hooks included: tokentax's pricing around calcAmtOut and calcAmtIn.
// Consecutive V4 hops run in one batch, where a token between two of them never moves as an ERC-20:
// each hop's tax on it is then charged though not paid, which under-quotes such a route, never
// over-quotes it.

// CalcAmtOut quotes amountIn, net of a sell tax, through the pool, and the output net of a buy tax.
func (p *PoolSimulator) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return p.calcAmtOutTaxed(param, p.calcAmtOut)
}

// calcAmtOutTaxed is CalcAmtOut with the pool's own quote, before taxes, made by quote.
func (p *PoolSimulator) calcAmtOutTaxed(param pool.CalcAmtOutParams,
	quote func(pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error)) (*pool.CalcAmtOutResult, error) {
	res, taxed, err := tokentax.CalcAmtOut(p.taxHandler, param, quote)
	if err != nil || taxed.EffectiveAmountIn == nil {
		return res, err
	}
	swapInfo, ok := res.SwapInfo.(SwapInfo)
	if !ok {
		return nil, ErrInvalidAmountOut
	}
	swapInfo.Taxed = taxed
	res.SwapInfo = swapInfo
	return res, nil
}

// CalcAmtIn is the inverse of CalcAmtOut: the output grossed up for a buy tax goes through the
// pool's exact-out quote, and the input it needs is grossed up for a sell tax.
func (p *PoolSimulator) CalcAmtIn(param pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	res, taxed, err := tokentax.CalcAmtIn(p.taxHandler, param, p.calcAmtIn)
	if err != nil || taxed.EffectiveAmountIn == nil {
		return res, err
	}
	swapInfo, ok := res.SwapInfo.(SwapInfo)
	if !ok {
		return nil, ErrInvalidAmountIn
	}
	swapInfo.Taxed = taxed
	res.SwapInfo = swapInfo
	return res, nil
}
