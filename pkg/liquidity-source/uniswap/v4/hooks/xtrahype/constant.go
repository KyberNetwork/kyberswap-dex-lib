package xtrahype

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const DexType = valueobject.ExchangeUniswapV4Xtrahype

// HookAddresses is XtraHook, Xtrahype's dynamic-fee hook on Kinetiq Elysium (flags beforeInitialize + beforeSwap
// only: no return deltas, no liquidity hooks).
var HookAddresses = []common.Address{
	common.HexToAddress("0xA38Bd13327A704cf2e48f7B2b27d6a7A20e42080"),
}

// ReferencePools maps a price source to the hook pools whose reference reads it, so its price updates (Recorded)
// re-track those pools. The USDC/WHYPE pool's reference is XtraHookReference (0x2327...FCbD): the 600 s average of
// Aerodrome's USDC/WHYPE pool, held within 0.5% of XlpHlFeed (Hyperliquid's HYPE oracle price, relayed from HyperEVM)
// while that answers. The average moves with time, so retrackSeconds bounds how far a tracked answer lags.
var ReferencePools = map[common.Address][]common.Hash{
	common.HexToAddress("0x6491DaB1f567438c137464b03FB1897F213870AE"): {
		common.HexToHash("0x079a6a5ec2aa0afd371fd5a4eaf55b7153d85c249be6f15087a804193087e1a1"),
	},
}

const (
	pips = 1_000_000

	// noReference is the gap priceGap reports for a reference that does not answer: the pool's maximum fee applies,
	// whichever way.
	noReference = 1<<24 - 1

	// staleMarginSeconds: a reference that expires within this many seconds of the quote is priced as expired (the
	// pool's maximum fee), so a route found now still holds when it lands.
	staleMarginSeconds = 30

	// retrackSeconds re-tracks a pool even without a log: a time-weighted reference moves by at most
	// retrackSeconds/span of the outside pool's move in that time (30/600 = 5%), a missed update log is caught.
	retrackSeconds = 30

	// hookGas: beforeSwap's cost (pool settings, slot0, the reference's quote). Measured cold against an unhooked
	// pool with the live hook code and XlpHlFeed as reference: 24k; XtraHookReference adds an observe on the outside
	// pool and the feed read, estimated at 21k more.
	hookGas int64 = 45_000
)

var (
	ErrPoolNotLive = errors.New("xtrahype: pool is not created through the hook or not tracked yet")
)
