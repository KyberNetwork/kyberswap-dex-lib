package efficientprop

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// The helpers below drive the native methods with the big.Int shapes the tests state their values in.

func quoteBig(s *PoolSimulator, p testutil.CalcAmountOutParams, limit pool.SwapLimit) (*testutil.CalcAmountOutResult, error) {
	return testutil.CalcAmountOutNative(s, p.TokenAmountIn, p.TokenOut, limit)
}

func quoteInBig(s *PoolSimulator, tokenIn string, out pool.TokenAmount, limit pool.SwapLimit) (
	*testutil.CalcAmountInResult, error) {
	res, err := s.CalcAmtIn(pool.CalcAmtInParams{TokenIn: tokenIn, Limit: limit,
		TokenAmountOut: pool.TokenAmt{Token: out.Token, Amount: *uint256.MustFromBig(out.Amount)}})
	if err != nil {
		return nil, err
	}
	amount := func(t *pool.TokenAmt) *pool.TokenAmount {
		if t == nil {
			return nil
		}
		return &pool.TokenAmount{Token: t.Token, Amount: t.Amount.ToBig()}
	}
	return &testutil.CalcAmountInResult{TokenAmountIn: amount(res.TokenAmountIn),
		RemainingTokenAmountOut: amount(res.RemainingTokenAmountOut), Gas: res.Gas, SwapInfo: res.SwapInfo}, nil
}

func updateBig(s *PoolSimulator, in, out pool.TokenAmount, swapInfo any, limit pool.SwapLimit) {
	amt := func(t pool.TokenAmount) pool.TokenAmt {
		return pool.TokenAmt{Token: t.Token, Amount: *uint256.MustFromBig(t.Amount)}
	}
	s.UpdateState(pool.UpdateStateParams{TokenAmountIn: amt(in), TokenAmountOut: amt(out), SwapInfo: swapInfo,
		SwapLimit: limit})
}

func limitsBig(s *PoolSimulator) map[string]*big.Int {
	return testutil.LegacySim{IPoolSim: s}.CalculateLimit()
}
