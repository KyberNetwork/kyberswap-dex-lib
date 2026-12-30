package flooramm

import (
	"math/big"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// maxAmountIn is the largest input CalcAmountOut takes (128 bits).
var maxAmountIn = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))

// CalcAmountIn is the inverse of CalcAmountOut: the least input whose CalcAmountOut covers TokenAmountOut, found by
// searching CalcAmountOut itself (its output never falls as its input grows), so the exact-in fees and rounding are the
// ones applied and there is no exact-out branch the program does not have. When the book cannot fill the whole amount
// (the walk's step bound, nothing left to bid), the input is the least that buys the most the book fills and the rest is
// RemainingTokenAmountOut. Pure: every probe quotes a copy of the book.
func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	if s.stale {
		return nil, ErrStaleAfterSwap
	}
	in, out := s.GetTokenIndex(params.TokenIn), s.GetTokenIndex(params.TokenAmountOut.Token)
	if in < 0 || out < 0 || in == out {
		return nil, ErrInvalidToken
	}
	want := params.TokenAmountOut.Amount
	if want == nil || want.Sign() <= 0 {
		return nil, ErrZeroOut
	}
	quote := func(amountIn *big.Int) (*pool.CalcAmountOutResult, *big.Int) {
		r, err := s.CalcAmountOut(pool.CalcAmountOutParams{
			TokenAmountIn: pool.TokenAmount{Token: params.TokenIn, Amount: amountIn},
			TokenOut:      params.TokenAmountOut.Token,
		})
		if err != nil {
			return nil, new(big.Int) // too small to trade (zero out, a sub-unit sell): nothing out
		}
		return r, r.TokenAmountOut.Amount
	}
	// grow the input until it covers the amount or the book stops filling more
	lo, hi := big.NewInt(0), big.NewInt(1)
	target := want
	for {
		r, got := quote(hi)
		if got.Cmp(target) >= 0 {
			break
		}
		if r != nil && r.RemainingTokenAmountIn != nil && r.RemainingTokenAmountIn.Amount.Sign() > 0 {
			target = got // the book's most: more input buys no more
			break
		}
		if hi.Cmp(maxAmountIn) >= 0 {
			if got.Sign() == 0 {
				return nil, ErrZeroOut
			}
			target = got
			break
		}
		lo.Set(hi)
		hi.Lsh(hi, 1)
		if hi.Cmp(maxAmountIn) > 0 {
			hi.Set(maxAmountIn)
		}
	}
	if target.Sign() == 0 {
		return nil, ErrZeroOut
	}
	// the least input in (lo, hi] whose output covers target
	one := big.NewInt(1)
	for new(big.Int).Sub(hi, lo).Cmp(one) > 0 {
		mid := new(big.Int).Add(lo, hi)
		mid.Rsh(mid, 1)
		if _, got := quote(mid); got.Cmp(target) >= 0 {
			hi = mid
		} else {
			lo = mid
		}
	}
	r, _ := quote(hi)
	if r == nil {
		return nil, ErrZeroOut
	}
	res := &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: params.TokenIn, Amount: hi},
		Fee:           r.Fee,
		Gas:           r.Gas,
		SwapInfo:      r.SwapInfo,
	}
	if target.Cmp(want) < 0 {
		res.RemainingTokenAmountOut = &pool.TokenAmount{Token: params.TokenAmountOut.Token,
			Amount: new(big.Int).Sub(want, target)}
	}
	return res, nil
}
