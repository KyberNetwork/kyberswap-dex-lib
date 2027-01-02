package quantamm

import (
	"errors"
)

const (
	DexType = "balancer-v3-quantamm"

	SubgraphPoolType = "QUANT_AMM_WEIGHTED"

	poolMethodGetQuantAMMWeightedPoolDynamicData   = "getQuantAMMWeightedPoolDynamicData"
	poolMethodGetQuantAMMWeightedPoolImmutableData = "getQuantAMMWeightedPoolImmutableData"

	baseGas = 500000
)

var (
	ErrMaxTradeSizeRatioExceeded = errors.New("max trade size ratio exceeded")
	// ErrMissingMaxTradeSizeRatio rejects a pool stored before the tracker backfilled maxTradeSizeRatio, which
	// every quote multiplies by; it builds again once the backfilled StaticExtra is saved.
	ErrMissingMaxTradeSizeRatio = errors.New("missing max trade size ratio")
)
