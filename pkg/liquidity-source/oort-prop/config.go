package oortprop

import (
	"slices"

	"github.com/ethereum/go-ethereum/common"
)

type Config struct {
	DexID string   `json:"dexID"`
	Pools []string `json:"pools"`
	// Executors are the msg.sender addresses KyberSwap swaps from.
	Executors []string `json:"executors"`
	// MinPriorityFeeCapWei lets the pool quote without an exemption once the
	// published priority fee cap reaches it. Zero means 0.03 gwei.
	MinPriorityFeeCapWei uint64 `json:"minPriorityFeeCapWei"`
}

const policyVersion = 1

// policyConfig is the canonical executor set and effective threshold used
// to produce the aggregate flags. Order and duplicates do not affect it.
type policyConfig struct {
	Executors            []common.Address `json:"executors"`
	MinPriorityFeeCapWei uint64           `json:"minPriorityFeeCapWei"`
}

func (c policyConfig) valid() bool {
	if len(c.Executors) == 0 || c.MinPriorityFeeCapWei == 0 {
		return false
	}
	var previous common.Address
	for _, a := range c.Executors {
		if previous.Cmp(a) >= 0 {
			return false
		}
		previous = a
	}
	return true
}

func (c policyConfig) equal(other policyConfig) bool {
	return c.MinPriorityFeeCapWei == other.MinPriorityFeeCapWei && slices.Equal(c.Executors, other.Executors)
}
