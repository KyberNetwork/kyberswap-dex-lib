package troymintprop

import (
	"errors"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

const (
	bps     = 10_000
	pxScale = 100_000_000 // feed prices are 1e8

	// staleMarginSecs covers the gap between the quote and the swap landing: the feed's markPx reads 0
	// once its tick is older than maxAge, and the swap then reverts StalePrice.
	staleMarginSecs = 5
	// refreshSecs is how soon after a refresh the pool asks to be tracked again: the mark moves with
	// every feed push, which the pool itself logs nothing for.
	refreshSecs      = 5
	livenessInterval = 20 * time.Second
	landingSecs      = 30 // how long after the quote the swap may land
	clockLagSecs     = 5  // block.timestamp may trail the quoting clock
)

// Gas of beforeSwap, which does the whole swap (the pool holds no liquidity and its curve never runs),
// on top of the PoolManager swap the v4 simulator already counts. Measured on Elysium with a V4Quoter
// swap of the market against the same swap with the hook's code replaced by a stub that takes the whole
// specified amount and does nothing else (plus ~3k for the hook call itself): a buy ~118.0k (it mints
// the quote claims to the vault and the treasury and the token into the PoolManager), a sell ~112.2k
// (it books the token claims and pendingBurn, burns the vault's quote claims and moves the cut).
const (
	gasBuy  int64 = 121000
	gasSell int64 = 115000
)

var (
	ErrNotRegistered      = errors.New("troymint: market not registered")
	ErrMarketPaused       = errors.New("troymint: market paused")
	ErrZeroAmount         = errors.New("troymint: zero amount")
	ErrStalePrice         = errors.New("troymint: stale price")
	ErrSwapTooLarge       = errors.New("troymint: swap too large")
	ErrBlockCapHit        = errors.New("troymint: block cap hit")
	ErrSupplyCapHit       = errors.New("troymint: supply cap hit")
	ErrNoLiquidity        = errors.New("troymint: vault float too small")
	ErrOverflow           = errors.New("troymint: arithmetic overflow")
	ErrUnexpectedResponse = errors.New("troymint: unexpected RPC response")
)

// HookAddresses are the Troy Mint hooks: Elysium (99901).
var HookAddresses = []common.Address{
	common.HexToAddress("0xdae7d38a1793943F08A39908339D69150F6eA888"), // elysium
}

// multicall3 is the canonical Multicall3 (the same deterministic address on every chain), read only for
// its getBlockNumber: the EVM's block.number, which the hook keys its per-block cap by. On an Arbitrum
// Orbit chain such as Elysium that is the parent chain's block number, which an Arbitrum-aware
// multicall (ArbMulticall2, reading ArbSys.arbBlockNumber) would not return.
const multicall3 = "0xca11bde05977b3631167028862be2a173976ca11"

var (
	uBps     = uint256.NewInt(bps)
	uPxScale = uint256.NewInt(pxScale)
)
