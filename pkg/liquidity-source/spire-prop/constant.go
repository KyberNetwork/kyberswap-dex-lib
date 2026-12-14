package spireprop

import (
	"errors"
	"time"
)

const (
	DexType = "spire-prop"
	// defaultGas is the average of 10 Tenderly measurements on Base of the executeSpireProp node
	// (SpirePropHelper 0x43b7...D0cE), approve excluded: WETH vault 76925 x4, 75471 x4; vault of
	// 0x46c8...ef5f 103246, 114502.
	defaultGas                = 82733
	defaultExecutionLagBlocks = 2

	// maxStateAge bounds a StaleCheck simulator by wall clock, measured from the
	// snapshot block timestamp. It guards against a dead tracker or maker.
	maxStateAge = 30 * time.Second

	feeDenominator         = 1_000_000
	maxTotalFeePips        = 500_000
	maxCallerSurchargePips = 100_000
	maxProtocolFeePips     = 1_000

	askPausedFlag = 1 << 0
	bidPausedFlag = 1 << 1
)

var (
	ErrInvalidState          = errors.New("spire-prop: invalid state")
	ErrStale                 = errors.New("spire-prop: pool state is stale")
	ErrInvalidToken          = errors.New("spire-prop: invalid token")
	ErrInvalidFloat          = errors.New("spire-prop: invalid float16")
	ErrInvalidAmount         = errors.New("spire-prop: invalid input amount")
	ErrNoQuote               = errors.New("spire-prop: no quote")
	ErrInvalidQuote          = errors.New("spire-prop: invalid quote")
	ErrPaused                = errors.New("spire-prop: pair or direction paused")
	ErrB20Paused             = errors.New("spire-prop: B20 paused or multiplier changed")
	ErrRefEpoch              = errors.New("spire-prop: quote reference epoch mismatch")
	ErrExpired               = errors.New("spire-prop: quote expired")
	ErrFee                   = errors.New("spire-prop: invalid fee")
	ErrOutOfBand             = errors.New("spire-prop: position outside collar")
	ErrInsufficientLiquidity = errors.New("spire-prop: input exceeds curve liquidity")
	ErrZeroOutput            = errors.New("spire-prop: zero output")
	ErrOutflowBucket         = errors.New("spire-prop: outflow bucket exceeded")
	ErrOverflow              = errors.New("spire-prop: arithmetic overflow")
)
