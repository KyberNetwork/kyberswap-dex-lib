package spirehypercoreprop

import (
	"errors"
	"time"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = valueobject.ExchangeSpireHyperCoreProp
	// defaultGas matches measured mainnet HyperEVM swapExactIn cost (~87k total tx gas).
	defaultGas = 85_000
	// MaxAge rejects quotes older than ~10 HyperEVM blocks (~1s/block).
	MaxAge = 10 * time.Second
	pips   = 1_000_000
	// spotPxPrecompile is HyperCore's spot price read precompile: uint32 spotIndex -> uint64 px.
	spotPxPrecompile = "0x0000000000000000000000000000000000000808"
)

var (
	ErrInvalidToken          = errors.New("spire-hypercore-prop: invalid token")
	ErrInvalidAmountOut      = errors.New("spire-hypercore-prop: invalid amount out")
	ErrZeroAmountIn          = errors.New("spire-hypercore-prop: zero amount in")
	ErrAmountInTooLarge      = errors.New("spire-hypercore-prop: amount in too large")
	ErrInsufficientLiquidity = errors.New("spire-hypercore-prop: insufficient liquidity")
	ErrPaused                = errors.New("spire-hypercore-prop: pool paused")
	ErrSpotDeviation         = errors.New("spire-hypercore-prop: core mid too far from spot price")
	ErrStale                 = errors.New("spire-hypercore-prop: pool state stale")
	ErrInvalidState          = errors.New("spire-hypercore-prop: invalid pool state")
	ErrNoQuote               = errors.New("spire-hypercore-prop: zero output")
)
