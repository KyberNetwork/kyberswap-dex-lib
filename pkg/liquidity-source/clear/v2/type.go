package clearv2

import (
	"github.com/holiman/uint256"
)

// StaticExtra is persisted once. BasePool is set on meta reserves only (never on a base
// reserve: the router tells base from meta by that key). Scales and IOUs are filled by the
// tracker and are indexed like the pool tokens; a meta reserve's bLP slot has scale 1.
type StaticExtra struct {
	BasePool string         `json:"basePool,omitempty"`
	Scales   []*uint256.Int `json:"scales,omitempty"`
	IOUs     []string       `json:"ious,omitempty"`
}

// Extra is the mutable state, indexed like the pool tokens. Price and Redemption are 1e18 par
// space and unset for a meta reserve's bLP slot (priced through the base reserve).
type Extra struct {
	Paused     bool           `json:"paused,omitempty"`
	Accounted  []*uint256.Int `json:"acc"`
	IOUSupply  []*uint256.Int `json:"iou"`
	Price      []*uint256.Int `json:"p,omitempty"`
	Redemption []*uint256.Int `json:"r,omitempty"`
	// Expiry is the unix time after which the oracle reverts for one of the priced tokens.
	Expiry           int64        `json:"exp"`
	SwapSpreadMinBps uint64       `json:"min"`
	TriggerBps       uint64       `json:"trig,omitempty"` // base: rebalanceTriggerBps
	TargetBaseLpBps  uint64       `json:"tgt,omitempty"`  // meta
	DeviationBps     uint64       `json:"dev,omitempty"`  // meta
	TotalSupply      *uint256.Int `json:"sup,omitempty"`  // base: bLP total supply
}

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
}
