package ambient

import (
	"math/big"

	"github.com/holiman/uint256"

	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

// Legacy big.Int forms, kept for the tests.

func (p *PoolSimulator) UpdateBalance(params pool.UpdateBalanceParams) {
	if params.SwapLimitBig != nil {
		panic("update with a swap limit through UpdateState")
	}
	p.UpdateState(pool.UpdateStateParams{
		TokenAmountIn: pool.TokenAmt{Token: params.TokenAmountIn.Token,
			Amount: *uint256.MustFromBig(params.TokenAmountIn.Amount)},
		TokenAmountOut: pool.TokenAmt{Token: params.TokenAmountOut.Token,
			Amount: *uint256.MustFromBig(params.TokenAmountOut.Amount)},
		SwapInfo: params.SwapInfo,
	})
}

// FlowToBig converts a signed two's-complement uint256 to *big.Int.
func FlowToBig(f uint256.Int) *big.Int {
	return u256.ToBig(&f)
}

func (p *PoolSimulator) CalcAmountOut(params pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
	if params.TokenAmountIn.Amount == nil || params.TokenAmountIn.Amount.Sign() <= 0 {
		return nil, ErrZeroAmount
	}
	amountIn, overflow := uint256.FromBig(params.TokenAmountIn.Amount)
	if overflow {
		return nil, ErrOverflow
	}

	q, err := p.quoteSwap(params.TokenAmountIn.Token, params.TokenOut, amountIn)
	if err != nil {
		return nil, err
	}

	if limit := params.Limit; limit != nil {
		if inventoryLimit := limit.GetLimit(p.ambientToken(q.tokenOutIndex)); inventoryLimit != nil &&
			q.amountOut.ToBig().Cmp(inventoryLimit) > 0 {
			return nil, pool.ErrNotEnoughInventory
		}
	}

	return &pool.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{
			Token:  params.TokenOut,
			Amount: q.amountOut.ToBig(),
		},
		Fee: &pool.TokenAmount{
			Token:  params.TokenOut,
			Amount: bignumber.ZeroBI,
		},
		RemainingTokenAmountIn: &pool.TokenAmount{
			Token:  params.TokenAmountIn.Token,
			Amount: q.remainingIn.ToBig(),
		},
		Gas:      q.gas,
		SwapInfo: SwapInfo{nextCurve: q.nextCurve},
	}, nil
}
