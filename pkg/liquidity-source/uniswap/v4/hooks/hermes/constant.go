package hermes

import (
	"errors"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// HookAddresses lists the Hermes hook on Elysium (chainId 99901). Hermes runs "sister" pools next
// to a token's launchpad ("main") pool and arbitrages the two inside the sister's swaps.
var HookAddresses = []common.Address{
	common.HexToAddress("0x2378c8F9c005c3F46545779E6219f37A4F9220c0"),
}

// exchange keeps Hermes pools under the exchange the generic hook handling already lists them as.
const exchange = valueobject.Exchange("uniswap-v4-fee")

const (
	// hookGas is the gas a swap through a Hermes pool can spend in the hook on top of the pool's own
	// swap: the captures are capped onchain at CAPTURE_GAS = 800,000 plus the profit bookkeeping.
	hookGas = 1_000_000

	// roundingMargin is taken off the capture's input, in wei: PoolManager rounds the capture and the
	// user's swap separately, the simulator prices both as one swap.
	roundingMargin = 2

	// The main pool's swaps log nothing on the sister pool, so the state is re-read on a schedule.
	refreshSecs      = 5
	livenessInterval = 20 * time.Second
	maxAgeSecs       = 60
)

var (
	ErrNotTracked  = errors.New("hermes: sister pool state not tracked")
	ErrStale       = errors.New("hermes: main pool state too old")
	ErrAcrossTicks = errors.New("hermes: capture crosses an initialized tick")
	ErrUsed        = errors.New("hermes: one swap per route, the afterSwap capture is not predictable")

	uQ96  = new(uint256.Int).Lsh(uint256.NewInt(1), 96)
	u1e6  = uint256.NewInt(1e6)
	u1e18 = uint256.NewInt(1e18)
	u1e30 = uint256.MustFromDecimal("1000000000000000000000000000000")
	u1e36 = uint256.MustFromDecimal("1000000000000000000000000000000000000")
)
