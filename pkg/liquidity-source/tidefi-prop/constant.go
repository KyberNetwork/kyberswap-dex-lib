package tidefiprop

import (
	"errors"
	"time"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = valueobject.ExchangeTideFiProp

	// defaultGas is the average pool gas of 16 v2 router swaps simulated on Base
	// and Robinhood (range 246968-352477, rising with the makers filled).
	defaultGas = 281_694

	// MaxAge gates how long a sampled ladder stays routable when the tracker
	// stalls. It is not the on-chain book expiry: v2 makers go stale 2-7s after
	// an update and keep re-posting, so swaps fill on newer books.
	MaxAge = 15 * time.Second

	// swapFeePpm is TideFi's per-caller fee tier (parts per million of
	// FEE_DENOMINATOR=1e6 on-chain), checked server-side against
	// msg.sender -- any other value reverts. Confirmed on-chain via quote()
	// from KyberSwap's executor address: only 0 validates until TideFi
	// assigns a nonzero tier.
	swapFeePpm = 0

	// takerAPITimeout bounds the whole discovery connect+read: the Taker
	// API pushes tidefi_markets immediately on connect, no request needed.
	takerAPITimeout = 10 * time.Second
)

var (
	ErrInsufficientLiquidity = errors.New("insufficient liquidity")
	ErrNoEngine              = errors.New("tidefi-prop: no engine from getEngine()")
)
