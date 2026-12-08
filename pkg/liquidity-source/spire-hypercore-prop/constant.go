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
)

var (
	ErrInvalidToken          = errors.New("spire-hypercore-prop: invalid token")
	ErrZeroAmountIn          = errors.New("spire-hypercore-prop: zero amount in")
	ErrAmountInTooLarge      = errors.New("spire-hypercore-prop: amount in too large")
	ErrInsufficientLiquidity = errors.New("spire-hypercore-prop: insufficient liquidity")
	ErrPaused                = errors.New("spire-hypercore-prop: pool paused")
	ErrStale                 = errors.New("spire-hypercore-prop: pool state stale")
	ErrInvalidState          = errors.New("spire-hypercore-prop: invalid pool state")
	ErrNoQuote               = errors.New("spire-hypercore-prop: zero output")
)
