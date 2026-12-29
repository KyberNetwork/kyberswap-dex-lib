package vooi

import "github.com/holiman/uint256"

const (
	DexTypeVooi = "vooi"
)

var (
	defaultGas  = Gas{Swap: 227000}
	minCovRatio = uint256.NewInt(1e16) // 1% of WAD
)

const (
	poolMethodLastIndex    = "lastIndex"
	poolMethodIndexToAsset = "indexToAsset"
	poolMethodPaused       = "paused"
	poolMethodA            = "a"
	poolMethodLpFee        = "lpFee"
)
