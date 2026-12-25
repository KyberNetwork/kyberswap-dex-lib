package syncswap

import "github.com/holiman/uint256"

type Metadata struct {
	Offset int `json:"offset"`
}

type ExtraClassicPool struct {
	SwapFee0To1   *uint256.Int `json:"swapFee0To1"`
	SwapFee1To0   *uint256.Int `json:"swapFee1To0"`
	VaultAddress  string       `json:"vaultAddress"`
	VaultBalance0 *uint256.Int `json:"vb0"`
	VaultBalance1 *uint256.Int `json:"vb1"`
}

type ExtraStablePool struct {
	SwapFee0To1 *uint256.Int `json:"swapFee0To1"`
	SwapFee1To0 *uint256.Int `json:"swapFee1To0"`

	Token0PrecisionMultiplier *uint256.Int `json:"token0PrecisionMultiplier"`
	Token1PrecisionMultiplier *uint256.Int `json:"token1PrecisionMultiplier"`

	VaultAddress  string       `json:"vaultAddress"`
	VaultBalance0 *uint256.Int `json:"vb0"`
	VaultBalance1 *uint256.Int `json:"vb1"`
}

type Meta struct {
	VaultAddress string `json:"vaultAddress"`
	BlockNumber  uint64 `json:"blockNumber"`
}

type Gas struct {
	Swap int64
}
