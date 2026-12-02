package ammalgam

import "errors"

const (
	DexType = "ammalgam-dlex"
	// Average of 16 gasleft() measurements on an Ethereum fork (8 pairs x 2 directions, tokenIn
	// transfer + v1.1.1 pair.swap, includes lending accrual when due). 4_203_673 / 16, rounded.
	defaultGas = int64(262_730)
)

var (
	ErrInvalidPool   = errors.New("invalid Ammalgam pool")
	ErrInvalidToken  = errors.New("invalid Ammalgam token")
	ErrInvalidAmount = errors.New("invalid Ammalgam amount")
	ErrZeroOutput    = errors.New("zero Ammalgam output")
	ErrReserveLimit  = errors.New("ammalgam reserve exceeds uint112")
)
