package fxdx

import "github.com/holiman/uint256"

type SwapInfo struct {
	Fee uint256.Int `json:"-"`
}

type Extra struct {
	Vault    *Vault      `json:"vault"`
	FeeUtils *FeeUtilsV2 `json:"feeUtils"`
}
