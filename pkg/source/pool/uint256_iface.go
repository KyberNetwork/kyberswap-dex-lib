package pool

import (
	"github.com/holiman/uint256"
)

type TokenAmt struct {
	Token     string
	Amount    uint256.Int
	AmountUsd float64
}

// CalcAmtOutParams needs TokenAmountIn and TokenOut. Limit is optional: a dex that needs none ignores it.
type CalcAmtOutParams struct {
	TokenAmountIn TokenAmt
	TokenOut      string
	Limit         SwapLimit
}

type CalcAmtOutResult struct {
	TokenAmountOut         *TokenAmt
	RemainingTokenAmountIn *TokenAmt
	Gas                    int64
	SwapInfo               any
}

// CalcAmtInParams needs TokenAmountOut and TokenIn. Limit is optional: a dex that needs none ignores it.
type CalcAmtInParams struct {
	TokenAmountOut TokenAmt
	TokenIn        string
	Limit          SwapLimit
}

type CalcAmtInResult struct {
	TokenAmountIn           *TokenAmt
	RemainingTokenAmountOut *TokenAmt
	Gas                     int64
	SwapInfo                any
}

// ICalcAmtOut is implemented by simulators that calculate amountOut natively in uint256.
type ICalcAmtOut interface {
	CalcAmtOut(params CalcAmtOutParams) (*CalcAmtOutResult, error)
}

// ICalcAmtIn is implemented by simulators that calculate amountIn natively in uint256.
// Callers should type-assert and approximate when absent.
type ICalcAmtIn interface {
	// CalcAmtIn reverses exact-in: the min amountIn for which CalcAmtOut gives TokenAmountOut. It is NOT on-chain
	// exact-out; swaps are always executed exact-in, so exact-in fees/rounding apply, not exact-out branches.
	CalcAmtIn(params CalcAmtInParams) (*CalcAmtInResult, error)
}

func (r *CalcAmtOutResult) IsValid() bool {
	return r.TokenAmountOut != nil && !r.TokenAmountOut.Amount.IsZero()
}

// UpdateStateParams has no fee: a pool that needs it in UpdateState carries it in its own SwapInfo.
type UpdateStateParams struct {
	TokenAmountIn  TokenAmt
	TokenAmountOut TokenAmt
	SwapInfo       any
	SwapLimit      SwapLimit
}

// IUpdateState is implemented by simulators that update their state from uint256 amounts.
type IUpdateState interface {
	UpdateState(params UpdateStateParams)
}

// IPoolSim is the pool simulator interface.
type IPoolSim interface {
	CalcAmtOut(params CalcAmtOutParams) (*CalcAmtOutResult, error)
	// CloneState clones IPoolSim to back up old state before UpdateState by a swap.
	// Returns nil if unimplemented.
	CloneState() IPoolSim
	// UpdateState updates the pool state after a swap.
	UpdateState(params UpdateStateParams)
	CanSwapTo(address string) []string
	CanSwapFrom(address string) []string
	GetTokens() []string
	GetReserves() []uint256.Int
	GetAddress() string
	GetExchange() string
	GetType() string
	GetMetaInfo(tokenIn, tokenOut string) any
	GetTokenIndex(address string) int
	CalcLimit() map[string]*uint256.Int
	// GetApprovalAddress returns the address that should be approved to spend tokenIn
	GetApprovalAddress(tokenIn, tokenOut string) string
}
