package etherfivampire

import (
	"errors"
)

const (
	DexType = "etherfi-vampire"

	vampire             = "0x9ffdf407cde9a93c47611799da23924af3ef764f"
	curveStETHToETHPool = "0xdc24316b9ae028f1497c275eb9192a3ea0f67022"

	unlimitedReserve = "1000000000000000000000"
)

var (
	ErrDepositCapReached = errors.New("deposit cap reached")
	ErrInvalidAmount     = errors.New("invalid amount")
	ErrInvalidTokenPair  = errors.New("invalid token pair")
)
