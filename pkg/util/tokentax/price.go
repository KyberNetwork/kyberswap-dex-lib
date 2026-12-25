package tokentax

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// Taxed is what a taxed swap moves at the pool, for its SwapInfo and UpdateState: the input
// after the sell tax and the output before the buy tax. Both nil for a swap the tax does not touch.
type Taxed struct {
	EffectiveAmountIn *uint256.Int
	GrossAmountOut    *uint256.Int
}

// CalcAmtOut prices a swap through quote, the pool's own untaxed exact-in quote: the input less
// its sell tax goes in, and the output comes out less its buy tax. That is how a swap runs when the
// pool is paid before it pays out (a V2 pair, a V4 PoolManager settled first, a V3 pool through a
// fee-on-transfer path). A swap neither side of which is taxed is quote's, untouched. Of one the pool
// fills in part, the input left over is what the swapper need not have sent, before its tax. The tax
// itself fails no quote; what the pool cannot do with what the tax leaves of the input (a few wei,
// worth no output) is the pool's error. Taxed holds integers of its own, shared with neither param,
// quote nor the result.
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
	// One as large as what was asked is in other units, as a Uniswap V4 pool's on Arc (the native currency's 18
	// decimals for its wrapped 6) or under a hook charging the output, and stands as the pool gives it.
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
	taxed := Taxed{EffectiveAmountIn: used.Clone(), GrossAmountOut: out.Clone()}
	if buy {
		deductTax(out, out, h.BuyTaxBps)
	}
	return result, taxed, nil
}

// CalcAmtIn is the inverse of CalcAmtOut through quote, the pool's own untaxed exact-out
// quote: the output grossed up for its buy tax goes in, and the input it needs comes out grossed up
// for its sell tax, each the least that covers. Of a swap the pool fills in part, the output left
// unfilled is what the swapper still misses, after its tax. A grossed-up output past what the pool
// holds is the pool's error: an untaxed quote would be cheaper than one of less output, for an output
// the pool cannot deliver. Taxed holds integers of its own, shared with neither param, quote nor the
// result.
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
	// A remainder in other units stands, as in CalcAmtOut.
	if left := result.RemainingTokenAmountOut; left != nil && !left.Amount.IsZero() && left.Amount.Lt(&filled) {
		filled.Sub(&filled, &left.Amount)
		net := filled
		if buy {
			deductTax(&net, &filled, h.BuyTaxBps)
		}
		left.Amount.Sub(&wanted, &net)
	}
	in := &result.TokenAmountIn.Amount
	taxed := Taxed{EffectiveAmountIn: in.Clone(), GrossAmountOut: filled.Clone()}
	if sell && !grossUpTax(in, in, h.SellTaxBps) {
		return nil, Taxed{}, ErrInvalidAmount
	}
	return result, taxed, nil
}
