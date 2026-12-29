package gyroeclp

import (
	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type Gas struct {
	Swap int64
}

type PoolMetaInfo struct {
	Vault           string `json:"vault"`
	PoolID          string `json:"poolId"`
	TokenOutIndex   int    `json:"tokenOutIndex"`
	BlockNumber     uint64 `json:"blockNumber"`
	ApprovalAddress string `json:"approvalAddress"`
}

type StaticExtra struct {
	PoolID        string `json:"poolId"`
	PoolType      string `json:"poolType"`
	PoolTypeVer   int    `json:"poolTypeVersion"`
	TokenDecimals []int  `json:"tokenDecimals"`
	Vault         string `json:"vault"`
}

type Extra struct {
	Paused            bool           `json:"paused"`
	SwapFeePercentage *uint256.Int   `json:"swapFeePercentage"`
	ParamsAlpha       *int256.Int    `json:"paramsAlpha"`
	ParamsBeta        *int256.Int    `json:"paramsBeta"`
	ParamsC           *int256.Int    `json:"paramsC"`
	ParamsS           *int256.Int    `json:"paramsS"`
	ParamsLambda      *int256.Int    `json:"paramsLambda"`
	TauAlphaX         *int256.Int    `json:"tauAlphaX"`
	TauAlphaY         *int256.Int    `json:"tauAlphaY"`
	TauBetaX          *int256.Int    `json:"tauBetaX"`
	TauBetaY          *int256.Int    `json:"tauBetaY"`
	U                 *int256.Int    `json:"u"`
	V                 *int256.Int    `json:"v"`
	W                 *int256.Int    `json:"w"`
	Z                 *int256.Int    `json:"z"`
	DSq               *int256.Int    `json:"dSq"`
	TokenRates        []*uint256.Int `json:"tokenRates"`
}

type TokenRatesResp struct {
	Rate0 *uint256.Int
	Rate1 *uint256.Int
}

type PoolTokensResp struct {
	Tokens          []common.Address
	Balances        []*uint256.Int
	LastChangeBlock *uint256.Int
}

type PausedStateResp struct {
	Paused              bool
	PauseWindowEndTime  *uint256.Int
	BufferPeriodEndTime *uint256.Int
}

type ECLPParamsResp struct {
	Params struct {
		Alpha  *int256.Int
		Beta   *int256.Int
		C      *int256.Int
		S      *int256.Int
		Lambda *int256.Int
	}

	D struct {
		TauAlpha struct {
			X *int256.Int
			Y *int256.Int
		}
		TauBeta struct {
			X *int256.Int
			Y *int256.Int
		}
		U   *int256.Int
		V   *int256.Int
		W   *int256.Int
		Z   *int256.Int
		DSq *int256.Int
	}
}

type RPCResp struct {
	PoolTokens        PoolTokensResp
	SwapFeePercentage *uint256.Int
	PausedState       PausedStateResp
	TokenRatesResp    TokenRatesResp
	ECLPParamsResp    ECLPParamsResp
	BlockNumber       uint64
}
