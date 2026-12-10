package tokentax

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Taxed is what a taxed swap moves at the pool, for its SwapInfo and UpdateBalance: the input
// after the sell tax and the output before the buy tax. Both nil for a swap the tax does not touch.
type Taxed struct {
	EffectiveAmountIn *big.Int
	GrossAmountOut    *big.Int
}

// CalcAmountOut prices a swap through quote, the pool's own untaxed exact-in quote: the input less
// its sell tax goes in, and the output comes out less its buy tax. That is how a swap runs when the
// pool is paid before it pays out (a V2 pair, a V4 PoolManager settled first, a V3 pool through a
// fee-on-transfer path). A swap neither side of which is taxed is quote's, untouched.
func CalcAmountOut(h Handler, param pool.CalcAmountOutParams,
	quote func(pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error)) (*pool.CalcAmountOutResult, Taxed, error) {
	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	sellTax, buyTax := h.HasSellTax(tokenIn), h.HasBuyTax(tokenOut)
	if !sellTax && !buyTax {
		res, err := quote(param)
		return res, Taxed{}, err
	}
	if h.Blocked(tokenIn, tokenOut) {
		return nil, Taxed{}, ErrTokenTaxed
	}

	amountIn, overflow := uint256.FromBig(param.TokenAmountIn.Amount)
	if overflow || amountIn.Sign() <= 0 {
		return nil, Taxed{}, ErrInvalidAmount
	}
	effectiveAmountIn := h.ApplySellTax(tokenIn, amountIn)
	if effectiveAmountIn.IsZero() {
		return nil, Taxed{}, ErrTokenTaxed
	}

	param.TokenAmountIn = pool.TokenAmount{Token: tokenIn, Amount: effectiveAmountIn.ToBig(),
		AmountUsd: param.TokenAmountIn.AmountUsd}
	result, err := quote(param)
	if err != nil {
		return nil, Taxed{}, err
	}
	if result.RemainingTokenAmountIn != nil && result.RemainingTokenAmountIn.Amount != nil &&
		result.RemainingTokenAmountIn.Amount.Sign() > 0 {
		return nil, Taxed{}, ErrTaxedPartialFill
	}

	grossAmountOut, overflow := uint256.FromBig(result.TokenAmountOut.Amount)
	if overflow {
		return nil, Taxed{}, ErrInvalidAmount
	}
	amountOut := h.ApplyBuyTax(tokenOut, grossAmountOut)
	if amountOut.IsZero() {
		if buyTax {
			return nil, Taxed{}, ErrTokenTaxed
		}
		return nil, Taxed{}, ErrInvalidAmount
	}

	taxed := Taxed{EffectiveAmountIn: effectiveAmountIn.ToBig(), // its own, not the one quote was given
		GrossAmountOut: result.TokenAmountOut.Amount}
	result.TokenAmountOut = &pool.TokenAmount{Token: result.TokenAmountOut.Token, Amount: amountOut.ToBig()}
	return result, taxed, nil
}

// CalcAmountIn is the inverse of CalcAmountOut through quote, the pool's own untaxed exact-out
// quote: the output grossed up for its buy tax goes in, and the input it needs comes out grossed up
// for its sell tax, each the least that covers.
func CalcAmountIn(h Handler, param pool.CalcAmountInParams,
	quote func(pool.CalcAmountInParams) (*pool.CalcAmountInResult, error)) (*pool.CalcAmountInResult, Taxed, error) {
	tokenIn, tokenOut := param.TokenIn, param.TokenAmountOut.Token
	sellTax, buyTax := h.HasSellTax(tokenIn), h.HasBuyTax(tokenOut)
	if !sellTax && !buyTax {
		res, err := quote(param)
		return res, Taxed{}, err
	}
	if h.Blocked(tokenIn, tokenOut) {
		return nil, Taxed{}, ErrTokenTaxed
	}

	amountOut, overflow := uint256.FromBig(param.TokenAmountOut.Amount)
	if overflow || amountOut.Sign() <= 0 {
		return nil, Taxed{}, ErrInvalidAmount
	}
	grossAmountOut := h.GrossUpBuyTax(tokenOut, amountOut)
	if grossAmountOut.Eq(big256.UMax) { // past uint256
		return nil, Taxed{}, ErrInvalidAmount
	}

	param.TokenAmountOut = pool.TokenAmount{Token: tokenOut, Amount: grossAmountOut.ToBig(),
		AmountUsd: param.TokenAmountOut.AmountUsd}
	result, err := quote(param)
	if err != nil {
		return nil, Taxed{}, err
	}
	if result.RemainingTokenAmountOut != nil && result.RemainingTokenAmountOut.Amount != nil &&
		result.RemainingTokenAmountOut.Amount.Sign() > 0 {
		return nil, Taxed{}, ErrTaxedPartialFill
	}

	effectiveAmountIn, overflow := uint256.FromBig(result.TokenAmountIn.Amount)
	if overflow {
		return nil, Taxed{}, ErrInvalidAmount
	}
	amountIn := h.GrossUpSellTax(tokenIn, effectiveAmountIn)
	if amountIn.Eq(big256.UMax) {
		return nil, Taxed{}, ErrInvalidAmount
	}

	taxed := Taxed{EffectiveAmountIn: result.TokenAmountIn.Amount,
		GrossAmountOut: grossAmountOut.ToBig()} // its own, not the one quote was given
	result.TokenAmountIn = &pool.TokenAmount{Token: result.TokenAmountIn.Token, Amount: amountIn.ToBig()}
	return result, taxed, nil
}
