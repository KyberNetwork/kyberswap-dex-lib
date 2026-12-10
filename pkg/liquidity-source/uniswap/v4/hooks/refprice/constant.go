package refprice

import (
	"errors"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

// HookAddresses are the deployed hooks. One hook serves one pair.
var HookAddresses = []common.Address{
	common.HexToAddress("0x4437cbb2ee06d312ed8781005e25336a7b9be888"), // Avalanche WETH.e/USDC
}

const (
	// gasBeforeSwap is the hook's gas on top of uniswapv4.DefaultGas.BaseGas, which the pool simulator
	// adds. The beforeSwap call was measured at 179k to 236k in swaps executed on Avalanche forks.
	gasBeforeSwap int64 = 230_000

	// refreshSeconds is how soon the pool wants to be tracked again: its price follows other pools,
	// which emit no log on this one.
	refreshSeconds = 2

	// maxAgeSeconds is how long sampled quotes are routed on after the tracker last confirmed them.
	maxAgeSeconds = 120

	// livenessInterval is how often the tracker restamps a pool whose samples do not change.
	livenessInterval = 30 * time.Second

	// The ladder runs geometrically from the largest possible fill down to 1/ladderSpan of it.
	ladderSpan = 1000
)

// rungs is the number of geometric sizes sampled in each direction.
var rungs = 24

// topRungs are extra sizes around the largest possible fill, as fractions of it: it is estimated at
// the Chainlink price, so the true edge lies near it, not on it.
var topRungs = []float64{0.98, 0.995, 0.999, 1.001}

var (
	ErrNotTracked    = errors.New("refprice: pool state is not tracked")
	ErrInvalidAmount = errors.New("refprice: invalid swap amount")
	ErrStale         = errors.New("refprice: sampled quotes are too old")
	ErrOutOfRange    = errors.New("refprice: amount is outside the sizes the hook fills")
	ErrInventory     = errors.New("refprice: not enough inventory left for this route")
)
