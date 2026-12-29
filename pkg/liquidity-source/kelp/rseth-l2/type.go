package rsethl2

import (
	"github.com/holiman/uint256"
)

type Extra struct {
	SupportedTokenOracles []string       `json:"sTOs"`
	SupportedTokenRates   []*uint256.Int `json:"sTRates"`
	RSETHRate             *uint256.Int   `json:"rsETHRate"`
	Fee                   *uint256.Int   `json:"fee"`
	NativeEnabled         bool           `json:"nativeEnabled"`
}

type PoolExtra struct {
	TokenInIsNative  bool   `json:"tokenInIsNative"`
	TokenOutIsNative bool   `json:"tokenOutIsNative"`
	BlockNumber      uint64 `json:"blockNumber"`
}
