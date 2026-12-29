package moonpot

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

// HookAddresses is MoonpotHook on Base. It serves the MPOT/USDC pools only (any other pair reverts WrongPool).
// Source: https://basescan.org/address/0x509d1B21fC8D331f1Bd4C2e1E39854e0e59b80cc#code
var HookAddresses = []common.Address{
	common.HexToAddress("0x509d1B21fC8D331f1Bd4C2e1E39854e0e59b80cc"),
}

const bps = 10_000

var (
	uBps = uint256.NewInt(bps)

	// The widest limits a swap may carry, as Uniswap's V4Router sends them.
	minSqrtPriceLimit = uint256.NewInt(4295128740) // TickMath.MIN_SQRT_PRICE + 1
	maxSqrtPriceLimit = uint256.MustFromDecimal("1461446703485210103287273052203988822378723970341")

	ErrNotTracked      = errors.New("moonpot: hook state not tracked")
	ErrBadState        = errors.New("moonpot: hook fee or sell limit out of range")
	ErrBeyondSellLimit = errors.New("moonpot: sale goes past the hook's sell limit")
)
