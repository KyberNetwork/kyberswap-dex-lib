package dollarstore

import (
	"errors"

	"github.com/holiman/uint256"
)

const (
	DexType = "dollarstore"

	// Hop gas with no queued orders, incl. the executor per-edge overhead (15,674) and without the approve:
	// average of Tenderly traces on Ethereum on 2026-12-29, 2 hub-hub and 4 spoke-hub swaps.
	gasHubSwap   int64 = 131903
	gasSpokeSwap int64 = 144877
	// Added per queued order a swap fills. Average of the first (112,033) and the second (56,652) order
	// matched on an Ethereum fork on 2026-12-29.
	queuePositionGas int64 = 84342
	// minOrder, maxQueuePositions and maxInlineSettle mirror QueueStorage and SwapRouteLib.
	minOrder          = 500e6
	maxQueuePositions = 150
	maxInlineSettle   = 8

	methodPoolCount          = "poolCount"
	methodGetPoolAssets      = "getPoolAssets"
	methodIsAssetListed      = "isAssetListed"
	methodAssetPoolID        = "assetPoolId"
	methodAssetScalingFactor = "assetScalingFactor"
	methodGetReserve         = "getReserve"
	methodGetSwapQuote       = "getSwapQuote"
	methodGetQueueDepth      = "getQueueDepth"
)

// maxQuoteAmount asks getSwapQuote for everything a direction can fill.
var maxQuoteAmount = new(uint256.Int).Lsh(uint256.NewInt(1), 128).ToBig()

var uMinOrder = uint256.NewInt(minOrder)

var (
	ErrInvalidToken          = errors.New("invalid token")
	ErrZeroAmount            = errors.New("amount below one unit")
	ErrInsufficientLiquidity = errors.New("insufficient liquidity")
	ErrInvalidState          = errors.New("invalid state")
)
