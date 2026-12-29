package vaultT1

import (
	"errors"
)

const (
	DexType = "fluid-vault-t1"
)

const ( // VaultLiquidationResolver methods
	VLRMethodGetAllSwapPaths    = "getAllSwapPaths"
	VLRMethodGetSwapForProtocol = "getSwapForProtocol"
)

const ()

var (
	ErrInvalidAmountIn     = errors.New("invalid amountIn: must be greater than zero")
	ErrInsufficientReserve = errors.New("insufficient reserve: tokenOut amount exceeds reserve")
	ErrInvalidRatio        = errors.New("invalid ratio")
	ErrTokenNotFound       = errors.New("token not found in the pool")
)

var (
	defaultGas = Gas{Liquidate: 1250000}
)
