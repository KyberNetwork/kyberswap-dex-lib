package ezeth

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

type PoolExtra struct {
	Paused                bool `json:"paused"`
	StrategyManagerPaused bool `json:"strategyManagerPaused"`

	CollateralTokenIndex map[string]int `json:"collateralTokenIndex"`

	// RestakeManager.calculateTVLs
	OperatorDelegatorTokenTVLs [][]*uint256.Int `json:"operatorDelegatorTokenTvls"`
	OperatorDelegatorTVLs      []*uint256.Int   `json:"operatorDelegatorTvls"`
	TotalTVL                   *uint256.Int     `json:"totalTvl"`

	// RestakeManager.chooseOperatorDelegatorForDeposit
	OperatorDelegatorAllocations []*uint256.Int `json:"operatorDelegatorAllocations"`

	// OperatorDelegator.tokenStrategyMapping
	TokenStrategyMapping []map[string]bool `json:"tokenStrategyMapping"`

	// ezETH.totalSupply
	TotalSupply *uint256.Int `json:"totalSupply"`

	// renzoOracle.tokenOracleLookup
	TokenOracleLookup map[string]Oracle `json:"tokenOracleLookup"`

	CollateralTokenTvlLimits map[string]*uint256.Int `json:"collateralTokenTvlLimits"`

	collaterals []*entity.PoolToken
}

// SwapInfo carries the collateral value a deposit adds to totalTVL.
type SwapInfo struct {
	TVLAdded *uint256.Int
}

type PoolMeta struct {
	BlockNumber    uint64 `json:"blockNumber"`
	RestakeManager string `json:"restakeManager"`
	EzETH          string `json:"ezEthToken"`
}
