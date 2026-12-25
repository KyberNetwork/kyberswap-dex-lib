package smardex

import "errors"

var (
	ErrZeroAmount               = errors.New("invalid zero amount")
	ErrSameAddress              = errors.New("invalid token in and token out are identical")
	ErrStateUnread              = errors.New("failed to read pool state")
	ErrInvalidTimestamp         = errors.New("current timestamp is less than priceAverageLastTimestamp")
	ErrInsufficientLiquidity    = errors.New("insufficient liquidity")
	ErrInsufficientPriceAverage = errors.New("insufficient price average")
	ErrDivisionByZero           = errors.New("division by zero")
	ErrOverflow                 = errors.New("math overflow")
)
