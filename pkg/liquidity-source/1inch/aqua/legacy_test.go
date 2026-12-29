package oneinchaqua

import (
	"math/big"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Test-only adapter: it keeps the big.Int call shapes of the tests and their expected values over the native
// methods. The fee is the one SwapInfo reports as collected.

type amountOutParams struct {
	TokenAmountIn pool.TokenAmount
	TokenOut      string
	Limit         pool.SwapLimit
}

type amountInParams struct {
	TokenAmountOut pool.TokenAmount
	TokenIn        string
	Limit          pool.SwapLimit
}

type updateParams struct {
	TokenAmountIn, TokenAmountOut, Fee pool.TokenAmount
	SwapInfo                           any
	SwapLimit                          pool.SwapLimit
}

func toAmt(t pool.TokenAmount) (amt pool.TokenAmt) {
	amt.Token = t.Token
	if t.Amount != nil {
		amt.Amount.SetFromBig(t.Amount)
	}
	return amt
}

func (s *PoolSimulator) fee(token string, info any) *pool.TokenAmount {
	return &pool.TokenAmount{Token: token, Amount: info.(*SwapInfo).FeeCollected.ToBig()}
}

func (s *PoolSimulator) CalcAmountOut(params amountOutParams) (*testutil.CalcAmountOutResult, error) {
	if a := params.TokenAmountIn.Amount; a == nil || a.Sign() <= 0 || a.BitLen() > 256 {
		if in, out := s.GetTokenIndex(params.TokenAmountIn.Token), s.GetTokenIndex(params.TokenOut); in >= 0 && out >= 0 && in != out {
			return nil, ErrInvalidAmountIn
		}
	}
	res, err := s.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: toAmt(params.TokenAmountIn),
		TokenOut: params.TokenOut, Limit: params.Limit})
	if err != nil {
		return nil, err
	}
	return &testutil.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: res.TokenAmountOut.Token, Amount: res.TokenAmountOut.Amount.ToBig()},
		Fee:            s.fee(params.TokenAmountIn.Token, res.SwapInfo),
		Gas:            res.Gas,
		SwapInfo:       res.SwapInfo,
	}, nil
}

func (s *PoolSimulator) CalcAmountIn(params amountInParams) (*testutil.CalcAmountInResult, error) {
	if a := params.TokenAmountOut.Amount; a == nil || a.Sign() <= 0 || a.BitLen() > 256 {
		if in, out := s.GetTokenIndex(params.TokenIn), s.GetTokenIndex(params.TokenAmountOut.Token); in >= 0 && out >= 0 && in != out {
			return nil, ErrInvalidAmountOut
		}
	}
	res, err := s.CalcAmtIn(pool.CalcAmtInParams{TokenAmountOut: toAmt(params.TokenAmountOut),
		TokenIn: params.TokenIn, Limit: params.Limit})
	if err != nil {
		return nil, err
	}
	return &testutil.CalcAmountInResult{
		TokenAmountIn:           &pool.TokenAmount{Token: res.TokenAmountIn.Token, Amount: res.TokenAmountIn.Amount.ToBig()},
		RemainingTokenAmountOut: &pool.TokenAmount{Token: res.RemainingTokenAmountOut.Token, Amount: res.RemainingTokenAmountOut.Amount.ToBig()},
		Fee:                     s.fee(params.TokenIn, res.SwapInfo),
		Gas:                     res.Gas,
		SwapInfo:                res.SwapInfo,
	}, nil
}

func (s *PoolSimulator) UpdateBalance(params updateParams) {
	s.UpdateState(pool.UpdateStateParams{TokenAmountIn: toAmt(params.TokenAmountIn),
		TokenAmountOut: toAmt(params.TokenAmountOut), SwapInfo: params.SwapInfo, SwapLimit: params.SwapLimit})
}

func (s *PoolSimulator) CalculateLimit() map[string]*big.Int {
	limits := s.CalcLimit()
	if limits == nil {
		return nil
	}
	out := make(map[string]*big.Int, len(limits))
	for k, v := range limits {
		out[k] = v.ToBig()
	}
	return out
}
