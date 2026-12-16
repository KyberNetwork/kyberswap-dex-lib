package euclideanhub

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type StaticExtra struct {
	LensAddress string `json:"lensAddress"`
}

type AssetState struct {
	Token              string       `json:"token"`
	IsQuote            bool         `json:"isQuote"`
	Active             bool         `json:"active"`
	Decimals           uint8        `json:"decimals"`
	HotReserve         *uint256.Int `json:"hotReserve"`
	LastVaultAssets    *uint256.Int `json:"lastVaultAssets"`
	LastSpotMidWad     *uint256.Int `json:"lastSpotMidWad"`
	LastUpdateTs       uint64       `json:"lastUpdateTs"`
	EwmaJumpPpm        uint32       `json:"ewmaJumpPpm"`
	EwmaBasisPpm       int32        `json:"ewmaBasisPpm"`
	LastSwapBlock      uint64       `json:"lastSwapBlock"`
	BlockInFlowPpm     uint32       `json:"blockInFlowPpm"`
	BlockOutFlowPpm    uint32       `json:"blockOutFlowPpm"`
	TargetWeightBps    uint16       `json:"targetWeightBps"`
	BaseHalfSpreadBps  uint16       `json:"baseHalfSpreadBps"`
	SkewBps            uint16       `json:"skewBps"`
	SizeImpactBps      uint16       `json:"sizeImpactBps"`
	MaxOracleSpreadBps uint16       `json:"maxOracleSpreadBps"`
	SpotMidWad         *uint256.Int `json:"spotMidWad"`
	L1SpreadBps        uint64       `json:"l1SpreadBps"`
	PerpMidWad         *uint256.Int `json:"perpMidWad"`
	OracleHealthy      bool         `json:"oracleHealthy"`
}

func (a *AssetState) clone() *AssetState {
	c := *a
	c.HotReserve = cloneU256(a.HotReserve)
	c.LastVaultAssets = cloneU256(a.LastVaultAssets)
	c.LastSpotMidWad = cloneU256(a.LastSpotMidWad)
	c.SpotMidWad = cloneU256(a.SpotMidWad)
	c.PerpMidWad = cloneU256(a.PerpMidWad)
	return &c
}

func cloneU256(v *uint256.Int) *uint256.Int {
	if v == nil {
		return new(uint256.Int)
	}
	return new(uint256.Int).Set(v)
}

type Extra struct {
	BlockNumber         uint64        `json:"blockNumber"`
	BlockTimestamp      uint64        `json:"blockTimestamp"`
	QuoteToken          string        `json:"quoteToken"`
	SwapsPaused         bool          `json:"swapsPaused"`
	RebalFloorBps       uint16        `json:"rebalFloorBps"`
	MaxHalfSpreadBps    uint16        `json:"maxHalfSpreadBps"`
	ProtocolFeeShareBps uint16        `json:"protocolFeeShareBps"`
	Assets              []*AssetState `json:"assets"`
}

type SwapInfo struct {
	SpreadPpm  uint64       `json:"spreadPpm"`
	ProtoFeeIn *uint256.Int `json:"protoFeeIn"`
	legIn      *legEval
	legOut     *legEval
}

type legEval struct {
	midWad          *uint256.Int
	basePlusSkewPpm uint64
	impactPpm       uint64
	perpLeadPpm     uint64
	newJumpPpm      uint32
	newBasisPpm     int32
	flowPpm         uint32
}

type PoolMeta struct {
	BlockNumber     uint64 `json:"blockNumber"`
	ApprovalAddress string `json:"approvalAddress"`
}

// ABI decoding structs matching EuclideanLens.getFullHubSnapshot(address).
type lensAssetSnapshot struct {
	Token              common.Address
	IsQuote            bool
	Active             bool
	Decimals           uint8
	Vault              common.Address
	HotReserve         *big.Int
	TrackedVaultShares *big.Int
	LastVaultAssets    *big.Int
	LiveVaultAssets    *big.Int
	ProtocolFees       *big.Int
	LastSpotMidWad     *big.Int
	LastUpdateTs       uint64
	EwmaJumpPpm        uint32
	EwmaBasisPpm       int32
	LastSwapBlock      uint64
	BlockInFlowPpm     uint32
	BlockOutFlowPpm    uint32
	SpotBboAsset       uint32
	PerpBboAsset       uint32
	SpotPxScale        uint64
	PerpPxScale        uint64
	TargetWeightBps    uint16
	BaseHalfSpreadBps  uint16
	SkewBps            uint16
	SizeImpactBps      uint16
	MaxOracleSpreadBps uint16
	SpotBidWad         *big.Int
	SpotAskWad         *big.Int
	SpotMidWad         *big.Int
	L1SpreadBps        *big.Int
	PerpMidWad         *big.Int
	OracleHealthy      bool
}

type lensHubSnapshot struct {
	BlockNumber         *big.Int
	BlockTimestamp      *big.Int
	QuoteToken          common.Address
	SwapsPaused         bool
	TotalSupply         *big.Int
	MaxNavWad           *big.Int
	BboPrecompile       common.Address
	RebalFloorBps       uint16
	MaxHalfSpreadBps    uint16
	ProtocolFeeShareBps uint16
	YieldFeeShareBps    uint16
	TargetHotBps        uint16
	MinHotBps           uint16
	MaxHotBps           uint16
	Assets              []lensAssetSnapshot
}
