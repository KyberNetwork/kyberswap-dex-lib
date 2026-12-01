package baibaiv2

import (
	"errors"
	"time"
)

const (
	DexType = "baibai-v2"
	// BaibaiV2Adapter execution estimate from live Base mainnet cold-account
	// fork measurements (~148.5k buy / ~147.2k sell).
	defaultGas                int64 = 150_000
	defaultExecutionLagBlocks       = 2

	// maxStateAge is the wall-clock bound past which a StaleCheck simulator
	// rejects a snapshot, measured from the snapshot block's timestamp. It
	// guards against a dead tracker or poster independently of the quote's
	// block-age projection.
	maxStateAge = 30 * time.Second

	feeDenominator         = 1_000_000
	maxTotalFeePips        = 500_000
	maxCallerSurchargePips = 100_000
	maxProtocolFeePips     = 1_000

	askPausedFlag = 1 << 0
	bidPausedFlag = 1 << 1
)

var (
	ErrInvalidState          = errors.New("baibai-v2: invalid state")
	ErrStale                 = errors.New("baibai-v2: pool state is stale")
	ErrInvalidToken          = errors.New("baibai-v2: invalid token")
	ErrInvalidFloat          = errors.New("baibai-v2: invalid float16")
	ErrInvalidAmount         = errors.New("baibai-v2: invalid input amount")
	ErrNoQuote               = errors.New("baibai-v2: no quote")
	ErrInvalidQuote          = errors.New("baibai-v2: invalid quote")
	ErrPaused                = errors.New("baibai-v2: pair or direction paused")
	ErrB20Paused             = errors.New("baibai-v2: B20 paused or multiplier changed")
	ErrRefEpoch              = errors.New("baibai-v2: quote reference epoch mismatch")
	ErrExpired               = errors.New("baibai-v2: quote expired")
	ErrFee                   = errors.New("baibai-v2: invalid fee")
	ErrOutOfBand             = errors.New("baibai-v2: position outside collar")
	ErrInsufficientLiquidity = errors.New("baibai-v2: input exceeds curve liquidity")
	ErrZeroOutput            = errors.New("baibai-v2: zero output")
	ErrOutflowBucket         = errors.New("baibai-v2: outflow bucket exceeded")
	ErrOverflow              = errors.New("baibai-v2: arithmetic overflow")
)
