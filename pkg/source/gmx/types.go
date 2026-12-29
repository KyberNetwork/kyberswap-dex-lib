package gmx

import "github.com/holiman/uint256"

type VaultAddress struct {
	Vault string `json:"vault"`
}

type Extra struct {
	Vault *Vault `json:"vault"`
}

// SwapInfo carries the fee from CalcAmtOut to UpdateState.
type SwapInfo struct {
	Fee uint256.Int `json:"-"`
}

type ChainID uint

type SecondaryPriceFeedVersion int

const (
	secondaryPriceFeedVersion1 SecondaryPriceFeedVersion = 1
	secondaryPriceFeedVersion2 SecondaryPriceFeedVersion = 2
)
