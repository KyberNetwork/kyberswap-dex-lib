package uniswaplo

import "errors"

var (
	ErrTokenInNotSupported   = errors.New("tokenIn is not supported")
	ErrNoOrderAvailable      = errors.New("no order available")
	ErrCannotFulfillAmountIn = errors.New("cannot fulfill amountIn")
	ErrInvalidOrderSelection = errors.New("invalid order selection")
)
