package cl

import (
	"github.com/holiman/uint256"

	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

var _ pool.IMultiAmtOutSimulator = (*PoolSimulator)(nil)

// CalcAmtOuts is CalcAmtOut at each of amountsIn (see pool.IMultiAmtOutSimulator). A swap of the pool's own tokens
// with no hook, or the base hook that changes nothing, is quoted with one walk of the pool for all the nonzero
// amounts; any other swap, and a zero amount (which the base hook path answers without the v3 math), is quoted by
// CalcAmtOut.
func (p *PoolSimulator) CalcAmtOuts(param pool.CalcAmtOutParams, amountsIn []uint256.Int) ([]pool.AmtOutQuote,
	error) {
	if err := pool.ValidateAmountsIn(amountsIn); err != nil {
		return nil, err
	}
	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	tokenInIndex, tokenOutIndex := p.GetTokenIndex(tokenIn), p.GetTokenIndex(tokenOut)
	quotes := make([]pool.AmtOutQuote, len(amountsIn))
	zeros := 0
	for zeros < len(amountsIn) && amountsIn[zeros].IsZero() {
		zeros++
	}
	if !p.walksAlone(tokenInIndex, tokenOutIndex) {
		zeros = len(amountsIn)
	}
	for i := range zeros {
		param.TokenAmountIn.Amount = amountsIn[i]
		quotes[i].Result, quotes[i].Err = p.CalcAmtOut(param)
	}
	if zeros == len(amountsIn) {
		return quotes, nil
	}

	// CalcAmtOut's steps for such a swap: the input in the currency's on-chain units, the v3 quote, the int128
	// check, the output back in the pool's units.
	scaled := amountsIn[zeros:]
	n := len(scaled)
	if p.staticExtra.IsNative[tokenInIndex] && p.chainID == valueobject.ChainIDArc {
		scaled = make([]uint256.Int, n)
		for i := range scaled {
			scaled[i] = amountsIn[zeros+i]
			if p.unwrapNativeU256(&scaled[i]) { // a scale up: still ascending, and every larger input overflows too
				n = i
				break
			}
		}
	}
	walked, err := p.PoolSimulator.CalcAmtOuts(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: tokenIn}, TokenOut: tokenOut, Limit: param.Limit}, scaled[:n])
	if err != nil {
		return nil, err
	}
	for i, q := range walked {
		if q.Err == nil {
			q.Err = p.finishWalked(q.Result, &scaled[i], tokenOutIndex)
		}
		if q.Err != nil {
			q.Result = nil
		}
		quotes[zeros+i] = q
	}
	for i := zeros + n; i < len(amountsIn); i++ {
		quotes[i].Err = uniswapv3.ErrOverflow
	}
	return quotes, nil
}

// finishWalked is CalcAmtOut's last steps on the v3 result res of the on-chain input amountIn, with no hook.
func (p *PoolSimulator) finishWalked(res *pool.CalcAmtOutResult, amountIn *uint256.Int, tokenOutIndex int) error {
	amountOut := &res.TokenAmountOut.Amount
	if err := uniswapv4.CheckInt128(amountIn, amountOut); err != nil {
		return err
	}
	if p.staticExtra.IsNative[tokenOutIndex] && p.chainID == valueobject.ChainIDArc {
		amountOut.Div(amountOut, arcNativeScale)
	}
	res.SwapInfo = SwapInfo{PoolSwapInfo: res.SwapInfo.(PoolSwapInfo)}
	return nil
}

// walksAlone reports whether CalcAmtOut prices a swap of the pool's token tokenInIndex for its token tokenOutIndex
// with the embedded v3 math and nothing more: no hook, or exactly the base hook, which changes no amount, fee or gas.
func (p *PoolSimulator) walksAlone(tokenInIndex, tokenOutIndex int) bool {
	if tokenInIndex < 0 || tokenOutIndex < 0 || tokenInIndex == tokenOutIndex {
		return false
	}
	_, base := p.hook.(*BaseHook)
	return p.hook == nil || base
}

// MultiAmtOutSimulator returns p: CalcAmtOuts matches p's CalcAmtOut (see pool.IMultiAmtOutSimulator).
func (p *PoolSimulator) MultiAmtOutSimulator() pool.IPoolSim { return p }
