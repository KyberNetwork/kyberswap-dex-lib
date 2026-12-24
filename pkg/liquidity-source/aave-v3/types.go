package aavev3

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type Extra struct {
	IsActive bool `json:"isActive,omitempty"`
	IsFrozen bool `json:"isFrozen,omitempty"`
	IsPaused bool `json:"isPaused,omitempty"`
}

type StaticExtra struct {
	AavePoolAddress string `json:"aavePoolAddress"`
}

type RPCReserveData struct {
	Data struct {
		Configuration               ReserveConfigurationMap
		LiquidityIndex              *uint256.Int
		CurrentLiquidityRate        *uint256.Int
		VariableBorrowIndex         *uint256.Int
		CurrentVariableBorrowRate   *uint256.Int
		CurrentStableBorrowRate     *uint256.Int
		LastUpdateTimestamp         uint64
		ID                          uint16
		ATokenAddress               common.Address
		StableDebtTokenAddress      common.Address
		VariableDebtTokenAddress    common.Address
		InterestRateStrategyAddress common.Address
		AccruedToTreasury           *uint256.Int
		Unbacked                    *uint256.Int
		IsolationModeTotalDebt      *uint256.Int
	}
}

type RPCConfiguration struct {
	Configuration struct {
		Data ReserveConfigurationMap
	}
	BlockNumber uint64
}

type ReserveConfigurationMap struct {
	Data *uint256.Int
}

type SwapInfo struct {
	IsSupply        bool   `json:"isSupply"`
	AavePoolAddress string `json:"aavePoolAddress"`
}

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
}
