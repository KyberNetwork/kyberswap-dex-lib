package ammalgam

import "errors"

const (
	DexType = "ammalgam-dlex"
	// Average of 16 executeAmmalgam calls (AmmalgamHelper 0x2F7e...2954) on an Ethereum fork, 8 pairs x
	// 2 directions, one cold transaction each with state reset: transfer, quote and pair.swap including
	// lending accrual. 5_896_763 / 16.
	defaultGas = int64(368_548)
)

var (
	ErrInvalidPool   = errors.New("invalid Ammalgam pool")
	ErrInvalidToken  = errors.New("invalid Ammalgam token")
	ErrInvalidAmount = errors.New("invalid Ammalgam amount")
	ErrZeroOutput    = errors.New("zero Ammalgam output")
	ErrReserveLimit  = errors.New("ammalgam reserve exceeds uint112")
)
