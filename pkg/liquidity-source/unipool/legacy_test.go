package unipool

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The big.Int forms of the quotes, kept for the tests. Fee is the part of amountIn the curve does not price,
// amountIn * totalFee / BPS, which native results no longer report.

func (s *PoolSimulator) fee(token string, amountIn *uint256.Int) *pool.TokenAmount {
	var fee uint256.Int
	fee.Add(s.feeLpBps, s.feePoolBps).Mul(amountIn, &fee).Div(&fee, bpsDivisorU)
	return &pool.TokenAmount{Token: token, Amount: fee.ToBig()}
}

func (s *PoolSimulator) CalcAmountOut(p testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	rawIn := p.TokenAmountIn.Amount
	if rawIn == nil || rawIn.Sign() < 0 || rawIn.BitLen() > 256 {
		return nil, ErrInvalidAmountIn
	}
	amountIn := uint256.MustFromBig(rawIn)
	res, err := s.CalcAmtOut(pool.CalcAmtOutParams{
		TokenAmountIn: pool.TokenAmt{Token: p.TokenAmountIn.Token, Amount: *amountIn},
		TokenOut:      p.TokenOut,
	})
	if err != nil {
		return nil, err
	}
	out := res.TokenAmountOut
	return &testutil.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: out.Token, Amount: out.Amount.ToBig()},
		Fee:            s.fee(p.TokenAmountIn.Token, amountIn),
		Gas:            res.Gas,
		SwapInfo:       res.SwapInfo,
	}, nil
}

func (s *PoolSimulator) CalcAmountIn(p testutil.CalcAmountInParams) (*testutil.CalcAmountInResult, error) {
	rawOut := p.TokenAmountOut.Amount
	if rawOut == nil || rawOut.Sign() < 0 || rawOut.BitLen() > 256 {
		return nil, ErrInvalidAmountOut
	}
	amountOut := uint256.MustFromBig(rawOut)
	res, err := s.CalcAmtIn(pool.CalcAmtInParams{
		TokenAmountOut: pool.TokenAmt{Token: p.TokenAmountOut.Token, Amount: *amountOut},
		TokenIn:        p.TokenIn,
	})
	if err != nil {
		return nil, err
	}
	in := res.TokenAmountIn
	return &testutil.CalcAmountInResult{
		TokenAmountIn: &pool.TokenAmount{Token: in.Token, Amount: in.Amount.ToBig()},
		Fee:           s.fee(p.TokenIn, &in.Amount),
		Gas:           res.Gas,
		SwapInfo:      res.SwapInfo,
	}, nil
}

func (s *PoolSimulator) UpdateBalance(p testutil.UpdateBalanceParams) {
	s.UpdateState(pool.UpdateStateParams{
		TokenAmountIn:  pool.TokenAmt{Token: p.TokenAmountIn.Token},
		TokenAmountOut: pool.TokenAmt{Token: p.TokenAmountOut.Token},
		SwapInfo:       p.SwapInfo,
	})
}
