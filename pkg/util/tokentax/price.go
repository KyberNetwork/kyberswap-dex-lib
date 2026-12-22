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
// fee-on-transfer path). A swap neither side of which is taxed is quote's, untouched. Of one the pool
// fills in part, the input left over is what the swapper need not have sent, before its tax. The tax
// itself fails no quote; what the pool cannot do with what the tax leaves of the input (a few wei,
// worth no output) is the pool's error. Taxed holds integers of its own, shared with neither param,
// quote nor the result.
func CalcAmountOut(h Handler, param pool.CalcAmountOutParams,
	quote func(pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error)) (*pool.CalcAmountOutResult, Taxed, error) {
	tokenIn, tokenOut := param.TokenAmountIn.Token, param.TokenOut
	sellTax, buyTax := h.HasSellTax(tokenIn), h.HasBuyTax(tokenOut)
	if !sellTax && !buyTax {
		res, err := quote(param)
		return res, Taxed{}, err
	}
	if !positive(param.TokenAmountIn.Amount) {
		return nil, Taxed{}, ErrInvalidAmount
	}

	offered := param.TokenAmountIn.Amount
	var taxed Taxed
	if sellTax {
		var amountIn uint256.Int
		if amountIn.SetFromBig(param.TokenAmountIn.Amount) {
			return nil, Taxed{}, ErrInvalidAmount
		}
		deductTax(&amountIn, &amountIn, h.SellTaxBps)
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
	if left := result.RemainingTokenAmountIn; partial(left, taxed.EffectiveAmountIn) {
		var used uint256.Int
		used.SetFromBig(taxed.EffectiveAmountIn.Sub(taxed.EffectiveAmountIn, left.Amount))
		if sellTax && !grossUpTax(&used, &used, h.SellTaxBps) {
			return nil, Taxed{}, ErrInvalidAmount
		}
		result.RemainingTokenAmountIn = &pool.TokenAmount{Token: left.Token,
			Amount: new(big.Int).Sub(offered, used.ToBig())}
	}

	grossAmountOut := result.TokenAmountOut.Amount
	if !positive(grossAmountOut) {
		return nil, Taxed{}, ErrInvalidAmount
	}
	var amountOut uint256.Int
	if amountOut.SetFromBig(grossAmountOut) {
		return nil, Taxed{}, ErrInvalidAmount
	}
	if buyTax {
		deductTax(&amountOut, &amountOut, h.BuyTaxBps)
	}
	taxed.GrossAmountOut = new(big.Int).Set(grossAmountOut)
	result.TokenAmountOut = &pool.TokenAmount{Token: result.TokenAmountOut.Token, Amount: amountOut.ToBig()}
	return result, taxed, nil
}

// CalcAmountIn is the inverse of CalcAmountOut through quote, the pool's own untaxed exact-out
// quote: the output grossed up for its buy tax goes in, and the input it needs comes out grossed up
// for its sell tax, each the least that covers. Of a swap the pool fills in part, the output left
// unfilled is what the swapper still misses, after its tax. A grossed-up output past what the pool
// holds is the pool's error: an untaxed quote would be cheaper than one of less output, for an output
// the pool cannot deliver. Taxed holds integers of its own, shared with neither param, quote nor the
// result.
func CalcAmountIn(h Handler, param pool.CalcAmountInParams,
	quote func(pool.CalcAmountInParams) (*pool.CalcAmountInResult, error)) (*pool.CalcAmountInResult, Taxed, error) {
	tokenIn, tokenOut := param.TokenIn, param.TokenAmountOut.Token
	sellTax, buyTax := h.HasSellTax(tokenIn), h.HasBuyTax(tokenOut)
	if !sellTax && !buyTax {
		res, err := quote(param)
		return res, Taxed{}, err
	}
	if !positive(param.TokenAmountOut.Amount) {
		return nil, Taxed{}, ErrInvalidAmount
	}

	wanted := param.TokenAmountOut.Amount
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
	if left := result.RemainingTokenAmountOut; partial(left, taxed.GrossAmountOut) {
		var filled uint256.Int
		filled.SetFromBig(taxed.GrossAmountOut.Sub(taxed.GrossAmountOut, left.Amount))
		if buyTax {
			deductTax(&filled, &filled, h.BuyTaxBps)
		}
		result.RemainingTokenAmountOut = &pool.TokenAmount{Token: left.Token,
			Amount: new(big.Int).Sub(wanted, filled.ToBig())}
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

// partial reports a remainder of a swap that amount was asked of. One as large as amount is in other
// units, as a Uniswap V4 pool's on Arc (the native currency's 18 decimals for its wrapped 6) or under a
// hook charging the output (its fee included), and stands as the pool gives it, as it does untaxed.
func partial(left *pool.TokenAmount, amount *big.Int) bool {
	return left != nil && positive(left.Amount) && left.Amount.Cmp(amount) < 0
}

// positive reports a set amount in (0, 2^256): a negative one would read as a huge uint256, and none
// can move 2^256.
func positive(amount *big.Int) bool {
	return amount != nil && amount.Sign() > 0 && amount.BitLen() <= 256
}

// CalcAmtOut applies the same taxes as CalcAmountOut to native uint256 quotes.
func CalcAmtOut(h Handler, param pool.CalcAmtOutParams,
	quote func(pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error)) (*pool.CalcAmtOutResult, Taxed, error) {
	sell, buy := h.HasSellTax(param.TokenAmountIn.Token), h.HasBuyTax(param.TokenOut)
	if !sell && !buy {
		res, err := quote(param)
		return res, Taxed{}, err
	}
	offered := param.TokenAmountIn.Amount
	if offered.IsZero() {
		return nil, Taxed{}, ErrInvalidAmount
	}
	if sell {
		deductTax(&param.TokenAmountIn.Amount, &offered, h.SellTaxBps)
	}
	result, err := quote(param)
	if err != nil {
		return nil, Taxed{}, err
	}
	used := param.TokenAmountIn.Amount
	if left := result.RemainingTokenAmountIn; left != nil && !left.Amount.IsZero() && left.Amount.Lt(&used) {
		used.Sub(&used, &left.Amount)
		gross := used
		if sell && !grossUpTax(&gross, &used, h.SellTaxBps) {
			return nil, Taxed{}, ErrInvalidAmount
		}
		left.Amount.Sub(&offered, &gross)
	}
	out := &result.TokenAmountOut.Amount
	if out.IsZero() {
		return nil, Taxed{}, ErrInvalidAmount
	}
	taxed := Taxed{EffectiveAmountIn: used.ToBig(), GrossAmountOut: out.ToBig()}
	if buy {
		deductTax(out, out, h.BuyTaxBps)
	}
	return result, taxed, nil
}

// CalcAmtIn reverses the taxes applied by CalcAmtOut.
func CalcAmtIn(h Handler, param pool.CalcAmtInParams,
	quote func(pool.CalcAmtInParams) (*pool.CalcAmtInResult, error)) (*pool.CalcAmtInResult, Taxed, error) {
	sell, buy := h.HasSellTax(param.TokenIn), h.HasBuyTax(param.TokenAmountOut.Token)
	if !sell && !buy {
		res, err := quote(param)
		return res, Taxed{}, err
	}
	wanted := param.TokenAmountOut.Amount
	if wanted.IsZero() || buy && !grossUpTax(&param.TokenAmountOut.Amount, &wanted, h.BuyTaxBps) {
		return nil, Taxed{}, ErrInvalidAmount
	}
	result, err := quote(param)
	if err != nil {
		return nil, Taxed{}, err
	}
	filled := param.TokenAmountOut.Amount
	if left := result.RemainingTokenAmountOut; left != nil && !left.Amount.IsZero() && left.Amount.Lt(&filled) {
		filled.Sub(&filled, &left.Amount)
		net := filled
		if buy {
			deductTax(&net, &filled, h.BuyTaxBps)
		}
		left.Amount.Sub(&wanted, &net)
	}
	in := &result.TokenAmountIn.Amount
	taxed := Taxed{EffectiveAmountIn: in.ToBig(), GrossAmountOut: filled.ToBig()}
	if sell && !grossUpTax(in, in, h.SellTaxBps) {
		return nil, Taxed{}, ErrInvalidAmount
	}
	return result, taxed, nil
}
