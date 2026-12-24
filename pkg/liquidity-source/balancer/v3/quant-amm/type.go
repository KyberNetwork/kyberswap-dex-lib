package quantamm

import (
	"github.com/KyberNetwork/int256"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v3/shared"
)

type StaticExtra struct {
	*shared.StaticExtra
	MaxTradeSizeRatio *uint256.Int `json:"mxTSR,omitempty"`
}

type Extra struct {
	*shared.Extra
	Weights         []*uint256.Int `json:"w,omitempty"`
	Multipliers     []*uint256.Int `json:"m,omitempty"`
	LastUpdateTime  uint64         `json:"u,omitempty"`
	LastInteropTime uint64         `json:"i,omitempty"`
}

type RpcResult struct {
	shared.RpcResult
	DynamicDataRpc
	ImmutableDataRpc
}

type DynamicDataRpc struct {
	DynamicData struct {
		BalancesLiveScaled18            []*uint256.Int
		TokenRates                      []*uint256.Int
		TotalSupply                     *uint256.Int
		IsPoolInitialized               bool
		IsPoolPaused                    bool
		IsPoolInRecoveryMode            bool
		FirstFourWeightsAndMultipliers  []*int256.Int
		SecondFourWeightsAndMultipliers []*int256.Int
		LastUpdateTime                  uint64
		LastInteropTime                 uint64
	}
}

type ImmutableDataRpc struct {
	ImmutableData struct {
		Tokens                   []common.Address
		OracleStalenessThreshold *uint256.Int
		PoolRegistry             *uint256.Int
		RuleParameters           [][]*int256.Int
		Lambda                   []uint64
		EpsilonMax               uint64
		AbsoluteWeightGuardRail  uint64
		UpdateInterval           uint64
		MaxTradeSizeRatio        *uint256.Int
	}
}
