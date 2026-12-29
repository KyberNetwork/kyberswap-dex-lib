package v2

import "github.com/holiman/uint256"

type Extra struct {
	ExchangeRateStored *uint256.Int `json:"exchangeRateStored,omitempty"`
	IsMintPaused       bool         `json:"isMintPaused,omitempty"`
}

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
}
