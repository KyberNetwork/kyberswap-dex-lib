package integral

import (
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/testutil"
)

// Legacy big.Int CalcAmountOut, CalcAmountIn and UpdateBalance, for the tests that pin their values.

func (p *PoolSimulator) CalcAmountOut(param testutil.CalcAmountOutParams) (*testutil.CalcAmountOutResult, error) {
	tokenAmtIn, tokenOut := param.TokenAmountIn, param.TokenOut
	tokenIn := tokenAmtIn.Token
	var amtRequired uint256.Int
	if amtRequired.SetFromBig(tokenAmtIn.Amount) {
		return nil, ErrInvalidAmountRequired
	}

	b := &calcAmountOutBacking{}
	if err := p.swap(tokenIn, tokenOut, &amtRequired, &b.o); err != nil {
		return nil, err
	} else if b.o.calculated.IsZero() {
		return nil, ErrZeroAmountCalculated
	}

	b.o.calculated.Neg(&b.o.calculated)
	b.out = pool.TokenAmount{Token: tokenOut, Amount: big256.ToBigBacked(&b.outBI, &b.outWords, &b.o.calculated)}
	b.remaining = pool.TokenAmount{Token: tokenIn,
		Amount: big256.ToBigBacked(&b.remainingBI, &b.remainingWords, &b.o.remaining)}
	b.fee = pool.TokenAmount{Token: tokenIn, Amount: big256.ToBigBacked(&b.feeBI, &b.feeWords, &b.o.fee)}
	b.res = testutil.CalcAmountOutResult{
		TokenAmountOut:         &b.out,
		RemainingTokenAmountIn: &b.remaining,
		Fee:                    &b.fee,
		Gas:                    b.o.gas,
		SwapInfo:               b.o.stateUpdate(),
	}
	return &b.res, nil
}

func (p *PoolSimulator) CalcAmountIn(param testutil.CalcAmountInParams) (*testutil.CalcAmountInResult, error) {
	tokenIn, tokenAmtOut := param.TokenIn, param.TokenAmountOut
	tokenOut := tokenAmtOut.Token
	var amtRequired uint256.Int
	if amtRequired.SetFromBig(tokenAmtOut.Amount) {
		return nil, ErrInvalidAmountRequired
	}

	b := &calcAmountInBacking{}
	if err := p.swap(tokenIn, tokenOut, amtRequired.Neg(&amtRequired), &b.o); err != nil {
		return nil, err
	} else if b.o.calculated.IsZero() {
		return nil, ErrZeroAmountCalculated
	}

	b.o.remaining.Neg(&b.o.remaining)
	b.in = pool.TokenAmount{Token: tokenIn, Amount: big256.ToBigBacked(&b.inBI, &b.inWords, &b.o.calculated)}
	b.remaining = pool.TokenAmount{Token: tokenOut,
		Amount: big256.ToBigBacked(&b.remainingBI, &b.remainingWords, &b.o.remaining)}
	b.fee = pool.TokenAmount{Token: tokenIn, Amount: big256.ToBigBacked(&b.feeBI, &b.feeWords, &b.o.fee)}
	b.res = testutil.CalcAmountInResult{
		TokenAmountIn:           &b.in,
		RemainingTokenAmountOut: &b.remaining,
		Fee:                     &b.fee,
		Gas:                     b.o.gas,
		SwapInfo:                b.o.stateUpdate(),
	}
	return &b.res, nil
}

// calcAmountOutBacking holds everything a CalcAmountOut result points to, so a quote costs one
// allocation for it plus the SwapInfo interface box.
type calcAmountOutBacking struct {
	res                                testutil.CalcAmountOutResult
	out, remaining, fee                pool.TokenAmount
	o                                  swapOutcome
	outBI, remainingBI, feeBI          big.Int
	outWords, remainingWords, feeWords [4]big.Word
}

// calcAmountInBacking is calcAmountOutBacking for CalcAmountIn.
type calcAmountInBacking struct {
	res                               testutil.CalcAmountInResult
	in, remaining, fee                pool.TokenAmount
	o                                 swapOutcome
	inBI, remainingBI, feeBI          big.Int
	inWords, remainingWords, feeWords [4]big.Word
}

func (p *PoolSimulator) UpdateBalance(params testutil.UpdateBalanceParams) {
	p.UpdateState(pool.UpdateStateParams{SwapInfo: params.SwapInfo})
}
