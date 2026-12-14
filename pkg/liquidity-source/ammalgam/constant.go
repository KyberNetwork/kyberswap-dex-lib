package ammalgam

import "errors"

const (
	DexType = "ammalgam-dlex"
	// Average of 16 executeAmmalgam (AmmalgamHelper 0x2F7e...2954) calls on an Ethereum fork (8 pairs x
	// 2 directions): transfer, on-chain quote and pair.swap with lending accrual when due. 4_281_463 / 16.
	defaultGas = int64(267_591)
)

var (
	ErrInvalidPool   = errors.New("invalid Ammalgam pool")
	ErrInvalidToken  = errors.New("invalid Ammalgam token")
	ErrInvalidAmount = errors.New("invalid Ammalgam amount")
	ErrZeroOutput    = errors.New("zero Ammalgam output")
	ErrReserveLimit  = errors.New("ammalgam reserve exceeds uint112")
)
