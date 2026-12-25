package ekuboob

import (
	"errors"
	"fmt"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

const (
	DexType = valueobject.ExchangeEkuboOB

	LevelTickSpacing int32 = 100
	MinLevel         int32 = -887_228
	MaxLevel         int32 = 887_228
	LevelIndexOffset int32 = 0x80_0000

	DefaultMaxLevelsPerSide uint64 = 512

	// LimitLevelBuffer is how many levels, of 1 bp each, a take may run past the last level its quote fills, so
	// that a maker trimming an order after the quote does not leave input unspent. It adds at most one bitmap word.
	LimitLevelBuffer int32 = 100

	// Gas constants calibrated against evm-contracts/snapshots/LimitOrdersGasTest.json
	// on top of Ekubo's route/settlement baseline (BaseGasCost = 56,502 in ekubo-v3)
	// plus cold LimitOrders contract access (2,500):
	//   - 1 partial level Core.forward(limitOrders): 22,547
	//   - 1 exhausted level Core.forward(limitOrders): 25,368 (+2,821 to write the bitmap word it is cleared from)
	//   - 10 exhausted levels Core.forward(limitOrders): 87,966 (+6,955 per extra level, exhausted or not)
	//   - each extra 256-level bitmap word spanned: +2,431
	BaseGasCost              int64 = 56_502
	ColdLimitOrdersAccessGas int64 = 2_500
	BaseTakeForwardGas       int64 = 22_547
	ClearedBitmapWordGas     int64 = 2_821
	ExtraLevelGas            int64 = 6_955
	ExtraBitmapWordGas       int64 = 2_431

	takeLogBytes           = 104
	setBatchHeaderBytes    = 60
	setBatchOperationBytes = 96
	setBatchFooterBytes    = 32
	setBatchBaseBytes      = setBatchHeaderBytes + setBatchFooterBytes
)

// depthScanWindow splits [MinLevel, MaxLevel] (1,774,457 levels = 6,933 bitmap words, ~18.6M gas per side)
// into 3 windows of ~2,311 bitmap words (~6.2M gas each) so every eth_call stays well below EIP-7825's 2^24
// (16,777,216) gas limit and standard RPC call caps.
type depthScanWindow struct {
	start int32
	limit int32
}

var (
	askScanWindows = [3]depthScanWindow{
		{start: MinLevel, limit: -295_743},
		{start: -295_742, limit: 295_742},
		{start: 295_743, limit: MaxLevel},
	}

	bidScanWindows = [3]depthScanWindow{
		{start: MaxLevel, limit: 295_743},
		{start: 295_742, limit: -295_742},
		{start: -295_743, limit: MinLevel},
	}

	// maxInt128 is 2^127 - 1, the maximum single-take specified or calculated amount supported by Core and LimitOrders.
	maxInt128 = new(uint256.Int).SubUint64(big256.U2Pow127, 1)

	// maxLevelDepth is 2 * (2^112 - 1), the maximum resting depth at a level across its head and queued cohorts.
	maxLevelDepth = new(uint256.Int).Lsh(big256.UMaxU112, 1)
)

var (
	ErrInvalidConfig     = errors.New("ekubo-ob: invalid config")
	ErrUnsupportedChain  = errors.New("ekubo-ob: unsupported chain")
	ErrInvalidPool       = errors.New("ekubo-ob: invalid pool")
	ErrUntrackedState    = errors.New("ekubo-ob: book state not tracked")
	ErrStaleState        = fmt.Errorf("%w: ekubo-ob book snapshot is stale", pool.ErrUnsupported)
	ErrEmptyBook         = errors.New("ekubo-ob: no liquidity on book side")
	ErrInsufficientDepth = errors.New("ekubo-ob: amount in exceeds the depth of the book")
	ErrInvalidToken      = errors.New("ekubo-ob: invalid token")
	ErrZeroAmount        = errors.New("ekubo-ob: zero amount")
	ErrAmountInTooSmall  = fmt.Errorf("%w: ekubo-ob input cannot buy one unit at best level", pool.ErrSwapAmountBelowMin)
	ErrAmountOverflow    = errors.New("ekubo-ob: amount exceeds int128")
	ErrSwapLimitExceeded = errors.New("ekubo-ob: swap limit exceeded")
	ErrInvalidLevel      = errors.New("ekubo-ob: invalid level")
	ErrDuplicateLevel    = errors.New("ekubo-ob: duplicate or unsorted level")
	ErrInvalidLog        = errors.New("ekubo-ob: invalid limit orders log")
	ErrReorg             = errors.New("ekubo-ob: removed log detected")
	ErrUnpinnedBlock     = errors.New("ekubo-ob: RPC call executed at unpinned block")
	ErrBookStateDrift    = errors.New("ekubo-ob: incremental log drifted from stored book depth")
	ErrTruncatedBook     = errors.New("ekubo-ob: log touches truncated book tail")
)
