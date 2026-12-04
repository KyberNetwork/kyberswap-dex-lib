package poseidon

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

const (
	pips    = 1_000_000 // LPFeeLibrary.MAX_LP_FEE
	bps     = 10_000
	pxScale = 100_000_000 // HyperCore prices are 1e8

	// refreshSecs is how soon after its last change the pool asks to be tracked again: the mark moves
	// with every feed push, which the pool itself logs nothing for.
	refreshSecs = 5
)

// Gas of the two callbacks on top of the PoolManager swap the v4 simulator already counts, measured on
// Elysium with a V4Quoter swap of the Poseidon pool against the same swap with the hook's code replaced
// by a stub that only returns the callback selectors (plus ~3k for the two hook calls themselves).
// beforeSwap reads the config, the feed (markPx, depth), slot0 through a self-call and the samples,
// rolls the sample (an SSTORE once per window) and emits; with no cut afterSwap returns at once:
// ~41.1k measured. A cut makes afterSwap mint the treasury's ERC-6909 claim and emit: ~14.4k more.
const (
	gasBeforeSwap int64 = 44000
	gasAfterSwap  int64 = 14500
)

var (
	ErrNotConfigured = errors.New("poseidon: pool not configured")
	ErrInvalidFee    = errors.New("poseidon: invalid fee config")
	ErrInvalidAmount = errors.New("poseidon: invalid swap amount")
)

// HookAddresses are the Poseidon hooks: Elysium (99901).
var HookAddresses = []common.Address{
	common.HexToAddress("0x37B62C41D5eC37F34050dcf66c75630b104120c4"), // elysium
}

var (
	uPxScale = uint256.NewInt(pxScale)
	u2Pow64  = new(uint256.Int).Lsh(uint256.NewInt(1), 64)
	u2Pow128 = new(uint256.Int).Lsh(uint256.NewInt(1), 128)
	uMaxU64  = new(uint256.Int).SetUint64(^uint64(0))
)

var ErrUnexpectedResponse = errors.New("poseidon: unexpected RPC response")
