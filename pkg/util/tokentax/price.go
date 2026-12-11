package tokentax

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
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
// fee-on-transfer path). A swap neither side of which is taxed is quote's, untouched. Taxed holds
// integers of its own, shared with neither param, quote nor the result.
func CalcAmountOut(h Handler, param pool.CalcAmountOutParams,
	quote func(pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error)) (*pool.CalcAmountOutResult, Taxed, error) {
	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	sellTax, buyTax := h.HasSellTax(tokenIn), h.HasBuyTax(tokenOut)
	if !sellTax && !buyTax {
		res, err := quote(param)
		return res, Taxed{}, err
	}
	if blocked(sellTax, h.SellTaxBps) || blocked(buyTax, h.BuyTaxBps) {
		return nil, Taxed{}, ErrTokenTaxed
	}
	if !positive(param.TokenAmountIn.Amount) {
		return nil, Taxed{}, ErrInvalidAmount
	}

	var taxed Taxed
	if sellTax {
		var amountIn uint256.Int
		if amountIn.SetFromBig(param.TokenAmountIn.Amount) {
			return nil, Taxed{}, ErrInvalidAmount
		}
		if deductTax(&amountIn, &amountIn, h.SellTaxBps).IsZero() {
			return nil, Taxed{}, ErrTokenTaxed
		}
		param.TokenAmountIn = pool.TokenAmount{Token: tokenIn, Amount: amountIn.ToBig(),
			AmountUsd: param.TokenAmountIn.AmountUsd}
		taxed.EffectiveAmountIn = amountIn.ToBig()
	} else {
		taxed.EffectiveAmountIn = new(big.Int).Set(param.TokenAmountIn.Amount)
	}

	result, err := quote(param)
	if err != nil {
		return nil, Taxed{}, err
	}
	if result.RemainingTokenAmountIn != nil && result.RemainingTokenAmountIn.Amount != nil &&
		result.RemainingTokenAmountIn.Amount.Sign() > 0 {
		return nil, Taxed{}, ErrTaxedPartialFill
	}

	grossAmountOut := result.TokenAmountOut.Amount
	if !positive(grossAmountOut) {
		return nil, Taxed{}, ErrInvalidAmount
	}
	var amountOut uint256.Int
	if amountOut.SetFromBig(grossAmountOut) {
		return nil, Taxed{}, ErrInvalidAmount
	}
	if buyTax && deductTax(&amountOut, &amountOut, h.BuyTaxBps).IsZero() {
		return nil, Taxed{}, ErrTokenTaxed
	}
	taxed.GrossAmountOut = new(big.Int).Set(grossAmountOut)
	result.TokenAmountOut = &pool.TokenAmount{Token: result.TokenAmountOut.Token, Amount: amountOut.ToBig()}
	return result, taxed, nil
}

// CalcAmountIn is the inverse of CalcAmountOut through quote, the pool's own untaxed exact-out
// quote: the output grossed up for its buy tax goes in, and the input it needs comes out grossed up
// for its sell tax, each the least that covers. Taxed holds integers of its own, shared with neither
// param, quote nor the result.
func CalcAmountIn(h Handler, param pool.CalcAmountInParams,
	quote func(pool.CalcAmountInParams) (*pool.CalcAmountInResult, error)) (*pool.CalcAmountInResult, Taxed, error) {
	tokenIn, tokenOut := param.TokenIn, param.TokenAmountOut.Token
	sellTax, buyTax := h.HasSellTax(tokenIn), h.HasBuyTax(tokenOut)
	if !sellTax && !buyTax {
		res, err := quote(param)
		return res, Taxed{}, err
	}
	if blocked(sellTax, h.SellTaxBps) || blocked(buyTax, h.BuyTaxBps) {
		return nil, Taxed{}, ErrTokenTaxed
	}
	if !positive(param.TokenAmountOut.Amount) {
		return nil, Taxed{}, ErrInvalidAmount
	}

	var taxed Taxed
	if buyTax {
		var amountOut uint256.Int
		if amountOut.SetFromBig(param.TokenAmountOut.Amount) ||
			!grossUpTax(&amountOut, &amountOut, h.BuyTaxBps) {
			return nil, Taxed{}, ErrInvalidAmount
		}
		param.TokenAmountOut = pool.TokenAmount{Token: tokenOut, Amount: amountOut.ToBig(),
			AmountUsd: param.TokenAmountOut.AmountUsd}
		taxed.GrossAmountOut = amountOut.ToBig()
	} else {
		taxed.GrossAmountOut = new(big.Int).Set(param.TokenAmountOut.Amount)
	}

	result, err := quote(param)
	if err != nil {
		return nil, Taxed{}, err
	}
	if result.RemainingTokenAmountOut != nil && result.RemainingTokenAmountOut.Amount != nil &&
		result.RemainingTokenAmountOut.Amount.Sign() > 0 {
		return nil, Taxed{}, ErrTaxedPartialFill
	}

	effectiveAmountIn := result.TokenAmountIn.Amount
	if effectiveAmountIn == nil || effectiveAmountIn.Sign() < 0 {
		return nil, Taxed{}, ErrInvalidAmount
	}
	var amountIn uint256.Int
	if amountIn.SetFromBig(effectiveAmountIn) || sellTax && !grossUpTax(&amountIn, &amountIn, h.SellTaxBps) {
		return nil, Taxed{}, ErrInvalidAmount
	}
	taxed.EffectiveAmountIn = new(big.Int).Set(effectiveAmountIn)
	result.TokenAmountIn = &pool.TokenAmount{Token: result.TokenAmountIn.Token, Amount: amountIn.ToBig()}
	return result, taxed, nil
}

// positive reports a set amount in (0, 2^256): a negative one would read as a huge uint256, and none
// can move 2^256.
func positive(amount *big.Int) bool {
	return amount != nil && amount.Sign() > 0 && amount.BitLen() <= 256
}
