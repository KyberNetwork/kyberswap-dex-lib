package stable

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type Gas struct {
	Swap int64
}

type Extra struct {
	Amp                       *uint256.Int   `json:"amp"`
	SwapFeePercentage         *uint256.Int   `json:"swapFeePercentage"`
	ProtocolSwapFeePercentage *uint256.Int   `json:"protocolSwapFeePercentage"`
	ScalingFactors            []*uint256.Int `json:"scalingFactors"`
	Paused                    bool           `json:"paused"`
}

type StaticExtra struct {
	PoolID             string              `json:"poolId"`
	PoolType           string              `json:"poolType"`
	PoolTypeVer        int                 `json:"poolTypeVersion"`
	PoolSpecialization uint8               `json:"poolSpecialization"`
	Vault              string              `json:"vault"`
	BatchSwapEnabled   bool                `json:"batchSwapEnabled"`
	BasePools          map[string][]string `json:"basePools,omitempty"`
}

type PoolTokens struct {
	Tokens          []common.Address
	Balances        []*uint256.Int
	LastChangeBlock *uint256.Int
}

type PausedState struct {
	Paused              bool
	PauseWindowEndTime  *uint256.Int
	BufferPeriodEndTime *uint256.Int
}

type AmplificationParameter struct {
	Value      *uint256.Int
	IsUpdating bool
	Precision  *uint256.Int
}

type PoolMetaInfo struct {
	Vault           string `json:"vault"`
	PoolID          string `json:"poolId"`
	TokenOutIndex   int    `json:"tokenOutIndex"`
	BlockNumber     uint64 `json:"blockNumber"`
	ApprovalAddress string `json:"approvalAddress"`
}

type rpcRes struct {
	Amp                       *uint256.Int
	PoolTokens                PoolTokens
	SwapFeePercentage         *uint256.Int
	ProtocolSwapFeePercentage *uint256.Int
	ScalingFactors            []*uint256.Int
	PausedState               PausedState
	BlockNumber               uint64
}
