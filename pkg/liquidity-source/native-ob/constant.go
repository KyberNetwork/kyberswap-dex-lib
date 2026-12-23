package nativeob

import (
	"errors"
	"time"

	orderbook "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/order-book"
)

// DexType is Native's Open Limit Order (OLO), a fully onchain order book.
const (
	DexType = "native-ob"

	maxAge = time.Minute

	maxFills  = 64 // bounds the gas of one take
	backups   = 3  // orders named past the quote, for when another taker fills a named one first
	listBatch = 100
	callBatch = 500

	defaultLogRange = 5_000
	logWindows      = 20  // getLogs calls one refresh makes at most while catching up
	reorgDepth      = 128 // logs this close to the head are read again on the next refresh

	flipProbes = 3 // positions past a busy one a flip may rest its order in; the router follows it there
	// eth_estimateGas of 1, 6 and 9 flips through swapRoute on mainnet: once per swap with flips, and per flip
	flipRouteGas = 26_160
	flipGas      = 55_248

	feeDenom = 1_000_000

	// price of tick t: (100_000 + t % perDecade) * 10^(t / perDecade - expOffset) quote wei per base wei
	mantissaBase = 100_000
	perDecade    = 900_000
	expOffset    = 43

	amountBits = 112
	sumBits    = 235
)

var (
	// executeGeneric frame on Tenderly: 72-76k for one or two fills, about 6k more per fill up to 18
	defaultGas = orderbook.Gas{Base: 66_000, Level: 6_000}

	ErrNoLiquidity  = errors.New("no liquidity")
	ErrAmountTooBig = errors.New("amount too big")
	ErrStale        = errors.New("pool state is stale")
	ErrInvalidToken = errors.New("invalid token")
)
