package gmxglp

import "github.com/holiman/uint256"

const (
	secondaryPriceFeedVersion1 SecondaryPriceFeedVersion = 1
	secondaryPriceFeedVersion2 SecondaryPriceFeedVersion = 2

	calcAmountOutTypeStake   = "stake"
	calcAmountOutTypeUnStake = "un-stake"
)

type VaultAddress struct {
	Vault string `json:"vault"`
}

type Extra struct {
	Vault           *Vault           `json:"vault"`
	GlpManager      *GlpManager      `json:"glpManager"`
	YearnTokenVault *YearnTokenVault `json:"yearnTokenVault"`
}

type Meta struct {
	StakeGLP        string `json:"stakeGLP"`
	GlpManager      string `json:"glpManager"`
	YearnVault      string `json:"yearnVault"`
	DirectionFlag   uint8  `json:"directionFlag"`
	ApprovalAddress string `json:"approvalAddress"`
	BlockNumber     uint64 `json:"blockNumber"`
}

type ChainID uint

type SecondaryPriceFeedVersion int

type gmxGlpSwapInfo struct {
	calcAmountOutType       string
	mintAmount              *uint256.Int
	amountAfterFees         *uint256.Int
	redemptionAmount        *uint256.Int
	usdgAmount              *uint256.Int
	yearnTokenVaultModified *YearnTokenVault
}
