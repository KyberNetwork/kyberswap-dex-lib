package efficientprop

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// The big.Int CalcAmountOut and CalcAmountIn, for the tests written to them.

type limitOfBig struct {
	pool.SwapLimit
	big pool.SwapLimitBig
}

func (l limitOfBig) GetLimit(key string) *uint256.Int {
	limit := l.big.GetLimit(key)
	if limit == nil {
		return nil
	}
	return uint256.MustFromBig(limit)
}

func ofBig(limit pool.SwapLimitBig) pool.SwapLimit {
	if limit == nil {
		return nil
	}
	return limitOfBig{big: limit}
}

func (s *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	amountIn, over := new(uint256.Int), false
	if a := params.TokenAmountIn.Amount; a != nil && a.Sign() > 0 {
		amountIn, over = uint256.FromBig(a)
	}
	if over {
		amountIn.SetAllOne()
	}
	res, err := s.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: params.TokenAmountIn.Token, Amount: *amountIn},
		TokenOut:      params.TokenOut, Limit: ofBig(params.Limit)})
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: res.TokenAmountOut.Token, Amount: res.TokenAmountOut.Amount.ToBig()},
		Fee:            &pool.TokenAmount{Token: params.TokenAmountIn.Token, Amount: new(big.Int)},
		Gas:            res.Gas, SwapInfo: res.SwapInfo}, nil
}

func (s *PoolSimulator) CalcAmountIn(params pool.CalcAmountInParams) (*pool.CalcAmountInResult, error) {
	want, over := new(uint256.Int), false
	if a := params.TokenAmountOut.Amount; a != nil && a.Sign() > 0 {
		want, over = uint256.FromBig(a)
	}
	if over {
		want.SetAllOne()
	}
	res, err := s.CalcAmtIn(pool.CalcAmtInParams{
		TokenAmountOut: pool.TokenAmt{Token: params.TokenAmountOut.Token, Amount: *want},
		TokenIn:        params.TokenIn, Limit: ofBig(params.Limit)})
	if err != nil {
		return nil, err
	}
	legacy := &pool.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: res.TokenAmountIn.Token, Amount: res.TokenAmountIn.Amount.ToBig()},
		Fee:           &pool.TokenAmount{Token: params.TokenIn, Amount: new(big.Int)},
		Gas:           res.Gas, SwapInfo: res.SwapInfo}
	if rest := res.RemainingTokenAmountOut; rest != nil {
		amount := rest.Amount.ToBig() // and what want lacks of an amount past 256 bits
		amount.Add(amount, new(big.Int).Sub(params.TokenAmountOut.Amount, want.ToBig()))
		legacy.RemainingTokenAmountOut = &pool.TokenAmount{Token: rest.Token, Amount: amount}
	}
	return legacy, nil
}
