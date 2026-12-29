package tricrypto

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// big.Int views of the simulator, for tests that hold big.Int values.

// toU256 converts an amount or balance to uint256, rejecting negative and too large values.
func toU256(b *big.Int) (z uint256.Int, err error) {
	if b.Sign() < 0 {
		return z, errNegativeAmount
	}
	if z.SetFromBig(b) {
		return z, ErrOverflow
	}
	return z, nil
}

// GetDy returns the amount out (after fee) and the fee for swapping dx of coin i to coin j.
func (t *PoolSimulator) GetDy(i int, j int, dx *big.Int) (*big.Int, *big.Int, error) {
	u, err := toU256(dx)
	if err != nil {
		return nil, nil, err
	}
	dy, fee, err := t.getDy(i, j, u)
	if err != nil {
		return nil, nil, err
	}
	return dy.ToBig(), fee.ToBig(), nil
}

// Exchange applies a swap of dx of coin i to coin j to the pool state and returns the amount out.
func (t *PoolSimulator) Exchange(i int, j int, dx *big.Int) (*big.Int, error) {
	u, err := toU256(dx)
	if err != nil {
		return nil, err
	}
	dy, err := t.exchange(i, j, u, nowUnix())
	if err != nil {
		return nil, err
	}
	return dy.ToBig(), nil
}

// CalcAmountOut runs CalcAmtOut and returns the big.Int result shape, with the fee from getDy.
func (t *PoolSimulator) CalcAmountOut(params testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	in := params.TokenAmountIn
	amt, err := toU256(in.Amount)
	if err != nil {
		return nil, err
	}
	res, err := t.CalcAmtOut(pool.CalcAmtOutParams{TokenAmountIn: pool.TokenAmt{Token: in.Token, Amount: amt},
		TokenOut: params.TokenOut})
	if err != nil {
		return nil, err
	}
	_, fee, err := t.getDy(t.GetTokenIndex(in.Token), t.GetTokenIndex(params.TokenOut), amt)
	if err != nil {
		return nil, err
	}
	return &testutil.CalcAmountOutResult{
		TokenAmountOut: &pool.TokenAmount{Token: params.TokenOut, Amount: res.TokenAmountOut.Amount.ToBig()},
		Fee:            &pool.TokenAmount{Token: params.TokenOut, Amount: fee.ToBig()},
		Gas:            res.Gas,
	}, nil
}

func (t *PoolSimulator) UpdateBalance(params testutil.UpdateBalanceParams) {
	amt := func(a pool.TokenAmount) pool.TokenAmt {
		return pool.TokenAmt{Token: a.Token, Amount: *uint256.MustFromBig(a.Amount)}
	}
	t.UpdateState(pool.UpdateStateParams{TokenAmountIn: amt(params.TokenAmountIn),
		TokenAmountOut: amt(params.TokenAmountOut), SwapInfo: params.SwapInfo})
}
