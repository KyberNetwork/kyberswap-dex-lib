package forteamm

import "errors"

const (
	DexType = "forte-amm"

	percentageDenom = 10_000

	// Exact integer average of four pool-gas measurements per direction (Tenderly sim, WETH/USDT pool).
	gasSellX = 125610
	gasBuyX  = 133078
)

const (
	methodX          = "x"
	methodTbc        = "tbc"
	methodFeeInfo    = "getFeeInfo"
	methodPaused     = "paused"
	methodXToken     = "xToken"
	methodYToken     = "yToken"
	methodBalanceOf  = "balanceOf"
	eventPoolCreated = "PoolCreated"
)

var (
	ErrInvalidToken     = errors.New("invalid token")
	ErrZeroAmount       = errors.New("zero amount")
	ErrPoolPaused       = errors.New("pool paused")
	ErrXOutOfBounds     = errors.New("x out of bounds")
	ErrDnTooLarge       = errors.New("dn too large")
	ErrZeroOutput       = errors.New("zero output")
	ErrInvalidState     = errors.New("invalid pool state")
	ErrInsufficientFees = errors.New("fees exceed amount")
	ErrInvalidConfig    = errors.New("invalid config")
	ErrInvalidEvent     = errors.New("invalid event")
)
