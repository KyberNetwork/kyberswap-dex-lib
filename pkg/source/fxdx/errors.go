package fxdx

import "errors"

var (
	ErrVaultSwapsNotEnabled                = errors.New("vault: swaps not enabled")
	ErrVaultMaxUsdfExceeded                = errors.New("vault: max USDF exceeded") // code: 51
	ErrVaultInvalidAmountIn                = errors.New("vault: invalid amountIn")  // code: 27
	ErrVaultInvalidIncrease                = errors.New("vault: invalid increase")  // code: 49
	ErrVaultTransferInUnderflow            = errors.New("vault: transferIn underflow")
	ErrVaultInsufficientTokenBalance       = errors.New("vault: insufficient token balance")
	ErrVaultPoolAmountExceeded             = errors.New("vault: poolAmount exceeded")
	ErrVaultReserveExceedsPool             = errors.New("vault: reserve exceeds pool") // code: 50
	ErrVaultPoolAmountLessThanBufferAmount = errors.New("vault: poolAmount < buffer")

	ErrVaultInvalidTokenWeights = errors.New("vault: invalid total token weights")

	ErrAmountOutZero = errors.New("amountOut is zero")

	ErrVaultPriceFeedInvalidPriceFeed         = errors.New("vaultPriceFeed: invalid price feed")
	ErrVaultPriceFeedInvalidPrice             = errors.New("vaultPriceFeed: invalid price")
	ErrVaultPriceFeedCouldNotFetchPrice       = errors.New("vaultPriceFeed: could not fetch price")
	ErrVaultPriceFeedChainlinkFeedsNotUpdated = errors.New("chainlink feeds are not being updated")

	ErrFeeUtilsV2IsNotInitialized = errors.New("feeUtilsV2: is not initialized")
)
