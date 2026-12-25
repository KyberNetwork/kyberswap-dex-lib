package unipoolv3

import (
	"math/big"

	"github.com/holiman/uint256"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The big.Int forms of the quotes, kept for the tests. Native results no longer report Fee: it is the fee of the
// same swap run again.

func toU256(v *big.Int) (res uint256.Int, ok bool) {
	if v == nil || v.Sign() < 0 || v.BitLen() > 256 {
		return res, false
	}
	res.SetFromBig(v)
	return res, true
}

func (s *PoolSimulator) legacyFee(token string, tokenOut string, amountIn *uint256.Int, now uint64) *pool.TokenAmount {
	res, err := sdk.SwapExactInCounted(s.state, s.GetTokenIndex(tokenOut) == 0, amountIn, now, minHint)
	if err != nil {
		panic(err)
	}
	return &pool.TokenAmount{Token: token, Amount: res.Fee.ToBig()}
}

func (s *PoolSimulator) CalcAmountOut(p testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	amountIn, ok := toU256(p.TokenAmountIn.Amount)
	if !ok {
		return nil, ErrInvalidAmountIn
	}
	res, err := s.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: p.TokenAmountIn.Token, Amount: amountIn},
		TokenOut:      p.TokenOut,
	})
	if err != nil {
		return nil, err
	}
	out := res.TokenAmountOut
	return &testutil.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: out.Token, Amount: out.Amount.ToBig()},
		Fee:            s.legacyFee(p.TokenAmountIn.Token, p.TokenOut, &amountIn, res.SwapInfo.(*SwapInfo).now),
		Gas:            res.Gas,
		SwapInfo:       res.SwapInfo,
	}, nil
}

func (s *PoolSimulator) CalcAmountIn(p testutil.CalcAmountInParams) (*testutil.CalcAmountInResult, error) {
	amountOut, ok := toU256(p.TokenAmountOut.Amount)
	if !ok {
		return nil, ErrInvalidAmountOut
	}
	res, err := s.CalcAmtIn(pool.CalcAmtInParams{
		TokenAmountOut: pool.TokenAmt{Token: p.TokenAmountOut.Token, Amount: amountOut},
		TokenIn:        p.TokenIn,
	})
	if err != nil {
		return nil, err
	}
	in := res.TokenAmountIn
	result := &testutil.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: in.Token, Amount: in.Amount.ToBig()},
		Fee:           s.legacyFee(p.TokenIn, p.TokenAmountOut.Token, &in.Amount, res.SwapInfo.(*SwapInfo).now),
		Gas:           res.Gas,
		SwapInfo:      res.SwapInfo,
	}
	if rem := res.RemainingTokenAmountOut; rem != nil {
		result.RemainingTokenAmountOut = &pool.TokenAmount{Token: rem.Token, Amount: rem.Amount.ToBig()}
	}
	return result, nil
}

func (s *PoolSimulator) UpdateBalance(p testutil.UpdateBalanceParams) {
	s.UpdateState(pool.UpdateStateParams{SwapInfo: p.SwapInfo})
}
