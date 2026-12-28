package dexv2

import (
	"github.com/KyberNetwork/int256"
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

type Gas struct {
	BaseGas          int64
	CrossInitTickGas int64
}

type SwapInfo struct {
	RemainingAmountIn     *v3Utils.Int256  `json:"rAI,omitempty"`
	NextStateSqrtRatioX96 *v3Utils.Uint160 `json:"nSqrtRx96"`
	NextStateTickCurrent  int              `json:"nT"`
	nextStateLiquidity    *v3Utils.Uint128
	amountInRawAdjusted   uint256.Int
	amountOutRawAdjusted  uint256.Int
	liquidityUsage        [2]liquidityUsage
	nextDynamicPacked     uint256.Int
}

type PoolMeta struct {
	BlockNumber uint64 `json:"blockNumber"`
	Dex         string `json:"dex"`
	ZeroForOne  bool   `json:"zeroForOne,omitempty"`
	DexType     uint32 `json:"dexType"`
	Fee         uint32 `json:"fee"`
	TickSpacing uint32 `json:"tickSpacing"`
	Controller  string `json:"controller,omitempty"`

	IsNativeIn  bool `json:"isNativeIn,omitempty"`
	IsNativeOut bool `json:"isNativeOut,omitempty"`
}

type Metadata struct {
	LastCreatedAtTimestamp int      `json:"lastCreatedAtTimestamp"`
	LastPoolIds            []string `json:"lastPoolIds"`
}

type SubgraphPool struct {
	ID          string `json:"id"`
	DexId       string `json:"dexId"`
	DexType     uint32 `json:"dexType"`
	Token0      string `json:"token0"`
	Token1      string `json:"token1"`
	Fee         uint32 `json:"fee"`
	TickSpacing uint32 `json:"tickSpacing"`
	Controller  string `json:"controller"`
	CreatedAt   int    `json:"createdAt"`
}

type TickResp struct {
	Tick           int    `json:"tick"`
	LiquidityGross string `json:"liquidityGross"`
	LiquidityNet   string `json:"liquidityNet"`
}

type StaticExtra struct {
	Dex                  string  `json:"dex"`
	DexType              uint32  `json:"dexType"`
	Fee                  uint32  `json:"fee"`
	TickSpacing          uint32  `json:"tickSpacing"`
	Controller           string  `json:"controller,omitempty"`
	IsNative             [2]bool `json:"isNative"`
	TrackLiquidityLimits bool    `json:"trackLiquidityLimits,omitempty"`
}

type Extra struct {
	Liquidity    *uint256.Int `json:"liquidity"`
	SqrtPriceX96 *uint256.Int `json:"sqrtPriceX96"`
	Tick         *int         `json:"tick"`
	Ticks        []Tick       `json:"ticks"`
	// TicksBlock is the block of the RPC snapshot the stored ticks were read at (bootstrap). Ticks already
	// include every position event up to it, and liquidity deltas are not idempotent, so replayed logs at or
	// before it must be dropped. It is set only by snapshots, never advanced by event batches: backfill chunks
	// and live blocks interleave, so "applied some later block" does not mean "applied every earlier one".
	// Zero (event-created pools, built from the first log) means nothing is dropped.
	TicksBlock uint64 `json:"ticksBlock,omitempty"`

	DexVariables2                 *uint256.Int `json:"dexVariables2"`
	Token0ExchangePricesAndConfig *uint256.Int `json:"token0ExchangePricesAndConfig"`
	Token1ExchangePricesAndConfig *uint256.Int `json:"token1ExchangePricesAndConfig"`

	TokenReserves *uint256.Int `json:"tokenReserves"`

	// SwapOutWithdraw/SwapOutBorrow, MaxCap, UnaccountedBorrow and LiquidityDebt
	// echo resolver data for inspection. LiquidityLimits is the enforced budget model.
	SwapOutWithdraw      [2]*uint256.Int     `json:"swapOutWithdraw"`
	SwapOutBorrow        [2]*uint256.Int     `json:"swapOutBorrow"`
	SnapshotBlock        uint64              `json:"snapshotBlock"`
	SnapshotTimestamp    uint64              `json:"snapshotTimestamp"`
	FloatBalance         [2]*uint256.Int     `json:"floatBalance"`
	MaxCap               [2]*uint256.Int     `json:"maxCap"`
	UnaccountedBorrow    [2]*int256.Int      `json:"unaccountedBorrow"`
	LiquidityDebt        [2]*uint256.Int     `json:"liquidityDebt"`
	WithdrawPaused       [2]bool             `json:"withdrawPaused"`
	SupplyPaused         [2]bool             `json:"supplyPaused"`
	PaybackPaused        [2]bool             `json:"paybackPaused"`
	BorrowPaused         [2]bool             `json:"borrowPaused"`
	LiquidityLimits      [2]*LiquidityLimits `json:"liquidityLimits,omitempty"`
	SupplyOnlySettlement bool                `json:"supplyOnlySettlement,omitempty"`
	// LensBlock is the block the ticks were last read whole at through the lens, 0 if never: every
	// log at or below it is already in them.
	LensBlock uint64 `json:"lensBlock,omitempty"`
}

type DexKey struct {
	Token0      common.Address
	Token1      common.Address
	Fee         *uint256.Int
	TickSpacing *uint256.Int
	Controller  common.Address
}

type DexVariables struct {
	CurrentTick          *int256.Int  `json:"currentTick"`
	CurrentSqrtPriceX96  *uint256.Int `json:"currentSqrtPriceX96"`
	FeeGrowthGlobal0X102 *uint256.Int `json:"feeGrowthGlobal0X102"`
	FeeGrowthGlobal1X102 *uint256.Int `json:"feeGrowthGlobal1X102"`
}

type DexVariables2 struct {
	ProtocolFee0To1                *uint256.Int `json:"protocolFee0To1"`
	ProtocolFee1To0                *uint256.Int `json:"protocolFee1To0"`
	ProtocolCutFee                 *uint256.Int `json:"protocolCutFee"`
	Token0Decimals                 *uint256.Int `json:"token0Decimals"`
	Token1Decimals                 *uint256.Int `json:"token1Decimals"`
	ActiveLiquidity                *uint256.Int `json:"activeLiquidity"`
	PoolAccountingFlag             bool         `json:"poolAccountingFlag"`
	FetchDynamicFeeFlag            bool         `json:"fetchDynamicFeeFlag"`
	FeeVersion                     *uint256.Int `json:"feeVersion"`
	LpFee                          *uint256.Int `json:"lpFee"`
	MaxDecayTime                   *uint256.Int `json:"maxDecayTime"`
	PriceImpactToFeeDivisionFactor *uint256.Int `json:"priceImpactToFeeDivisionFactor"`
	MinFee                         *uint256.Int `json:"minFee"`
	MaxFee                         *uint256.Int `json:"maxFee"`
	NetPriceImpact                 *int256.Int  `json:"netPriceImpact"`
	LastUpdateTimestamp            *uint256.Int `json:"lastUpdateTimestamp"`
	DecayTimeRemaining             *uint256.Int `json:"decayTimeRemaining"`
}

type DexPoolState struct {
	DexId           common.Hash     `json:"dexId"`
	DexPriceParsed  *uint256.Int    `json:"dexPriceParsed"`
	DexPoolStateRaw DexPoolStateRaw `json:"dexPoolStateRaw"`
}

type DexPoolStateRaw struct {
	DexVariablesPacked    *uint256.Int  `json:"dexVariablesPacked"`
	DexVariables2Packed   *uint256.Int  `json:"dexVariables2Packed"`
	DexVariablesUnpacked  DexVariables  `json:"dexVariablesUnpacked"`
	DexVariables2Unpacked DexVariables2 `json:"dexVariables2Unpacked"`
}

type Tick struct {
	Index          int          `json:"index"`
	LiquidityGross *uint256.Int `json:"liquidityGross"`
	LiquidityNet   *int256.Int  `json:"liquidityNet"`
}

type CalculatedVars struct {
	Token0NumeratorPrecision   *uint256.Int
	Token0DenominatorPrecision *uint256.Int
	Token1NumeratorPrecision   *uint256.Int
	Token1DenominatorPrecision *uint256.Int

	Token0SupplyExchangePrice *uint256.Int
	Token0BorrowExchangePrice *uint256.Int
	Token1SupplyExchangePrice *uint256.Int
	Token1BorrowExchangePrice *uint256.Int
}

// events

type logInitializeEvent struct {
	DexType      uint256.Int
	DexId        [32]byte
	DexKey       DexKey
	SqrtPriceX96 uint256.Int
}

// positionEvent is LogDeposit, LogWithdraw, LogBorrow or LogPayback; only one of the raw
// liquidity deltas is filled. Read fields are pointers: nil on a log with no data, as abigen's.
type positionEvent struct {
	DexType                            uint256.Int
	DexId                              [32]byte
	User                               common.Address
	TickLower, TickUpper               *int32
	PositionSalt                       [32]byte
	Amount0, Amount1                   uint256.Int
	FeeAccruedToken0, FeeAccruedToken1 uint256.Int
	LiquidityIncreaseRaw               *uint256.Int
	LiquidityDecreaseRaw               *uint256.Int
}

// swapEvent is LogSwapIn or LogSwapOut.
type swapEvent struct {
	DexType             uint256.Int
	DexId               [32]byte
	User                common.Address
	Swap0To1            bool
	AmountIn, AmountOut uint256.Int
	Word6, Word7        uint256.Int
}
