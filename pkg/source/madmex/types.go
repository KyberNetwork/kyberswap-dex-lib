package madmex

import "github.com/holiman/uint256"

type VaultAddress struct {
	Vault string `json:"vault"`
}

type Extra struct {
	Vault *Vault `json:"vault"`
}

type ChainID uint

type SecondaryPriceFeedVersion int

const POLYGON ChainID = 137

const (
	SecondaryPriceFeedVersion1       SecondaryPriceFeedVersion = 1
	SecondaryPriceFeedVersion2       SecondaryPriceFeedVersion = 2
	DefaultSecondaryPriceFeedVersion                           = SecondaryPriceFeedVersion2
)

// SwapInfo carries the fee from CalcAmtOut to UpdateState.
type SwapInfo struct {
	Fee uint256.Int `json:"-"`
}
