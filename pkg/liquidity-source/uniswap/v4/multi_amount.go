package uniswapv4

import (
	"github.com/holiman/uint256"

	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var _ pool.IMultiAmtOutSimulator = (*PoolSimulator)(nil)

// CalcAmtOuts is CalcAmtOut at each of amountsIn (see pool.IMultiAmtOutSimulator). A swap CalcAmtOut prices with the
// embedded uniswap-v3 math alone (no beforeSwap or afterSwap hook, both tokens the pool's own, no Few unwrap, no
// transfer tax) is quoted with one walk of the pool for all the amounts; any other is quoted by CalcAmtOut per amount.
func (p *PoolSimulator) CalcAmtOuts(param pool.CalcAmtOutParams, amountsIn []uint256.Int) ([]pool.AmtOutQuote,
	error) {
	if err := pool.ValidateAmountsIn(amountsIn); err != nil {
		return nil, err
	}
	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenOut)
	if !p.walksAlone(tokenIn, tokenOut, tokenInIndex, tokenOutIndex) {
		quotes := make([]pool.AmtOutQuote, len(amountsIn))
		for i := range amountsIn {
			param.TokenAmountIn.Amount = amountsIn[i]
			quotes[i].Result, quotes[i].Err = p.CalcAmtOut(param)
		}
		return quotes, nil
	}

	// CalcAmtOut's steps for such a swap: the input in the currency's on-chain units, the v3 quote at the
	// direction's swap fee, the int128 check, the output back in the pool's units.
	scaled, n := amountsIn, len(amountsIn)
	if p.staticExtra.IsNative[tokenInIndex] && p.chainID == valueobject.ChainIDArc {
		scaled = make([]uint256.Int, len(amountsIn))
		for i := range amountsIn {
			scaled[i] = amountsIn[i]
			if p.unwrapNativeU256(&scaled[i]) { // a scale up: still ascending, and every larger input overflows too
				n = i
				break
			}
		}
	}
	swapFee, _ := p.swapFee(tokenInIndex == 0, nil) // fails only on a beforeSwap override
	walked, err := p.withSwapFee(swapFee).CalcAmtOuts(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: tokenIn}, TokenOut: tokenOut, Limit: param.Limit}, scaled[:n])
	if err != nil {
		return nil, err
	}
	quotes := make([]pool.AmtOutQuote, len(amountsIn))
	for i := range walked {
		if walked[i].Err == nil {
			walked[i].Err = p.finishWalked(walked[i].Result, &scaled[i], tokenOutIndex)
		}
		if walked[i].Err != nil {
			walked[i].Result = nil
		}
		quotes[i] = walked[i]
	}
	for i := n; i < len(amountsIn); i++ {
		quotes[i].Err = uniswapv3.ErrOverflow
	}
	return quotes, nil
}

// finishWalked is CalcAmtOut's last steps on the v3 result res of the on-chain input amountIn, with no hook.
func (p *PoolSimulator) finishWalked(res *pool.CalcAmtOutResult, amountIn *uint256.Int, tokenOutIndex int) error {
	amountOut := &res.TokenAmountOut.Amount
	if err := CheckInt128(amountIn, amountOut); err != nil {
		return err
	}
	if p.staticExtra.IsNative[tokenOutIndex] {
		p.wrapNativeU256(amountOut)
	}
	res.SwapInfo = SwapInfo{PoolSwapInfo: res.SwapInfo.(PoolSwapInfo)}
	return nil
}

// walksAlone reports whether CalcAmtOut prices a swap of the pool's token tokenInIndex for its token tokenOutIndex
// with the embedded v3 math and nothing more: no token wrapper, no Few unwrap, no swap hook and no transfer tax.
func (p *PoolSimulator) walksAlone(tokenIn, tokenOut string, tokenInIndex, tokenOutIndex int) bool {
	if tokenInIndex < 0 || tokenOutIndex < 0 || tokenInIndex == tokenOutIndex ||
		p.fewWrapperIdx >= 0 && tokenInIndex == p.fewWrapperIdx || p.taxHandler.Taxes(tokenIn, tokenOut) {
		return false
	}
	return !p.hookSwaps()
}

// MultiAmtOutSimulator returns p: CalcAmtOuts matches p's CalcAmtOut (see pool.IMultiAmtOutSimulator).
func (p *PoolSimulator) MultiAmtOutSimulator() pool.IPoolSim { return p }
