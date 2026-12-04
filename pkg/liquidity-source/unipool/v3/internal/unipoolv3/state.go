package unipoolv3

import (
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
)

// State is all a swap reads or writes of one pair: its storage (IUniPoolPairCore.Storage), both tokens'
// balanceOf(pair) and the transient storage of the transaction in progress. The grids hold every tick whose storage is
// not zero, so it stays whole through any number of swaps.
//
// Fields are named as in Solidity and hold the storage value: a Go integer up to 64 bits, a uint256.Int past it, in two's
// complement when signed. A State is never written once a swap can read it: SwapExactIn copies the slices it changes.
type State struct {
	// Pair is the pair-level part of the storage.
	Pair Pair
	// Token are Storage.token0 and Storage.token1 (TokenStorage), scalars and balances.
	Token [2]Token
	// Exec are the two exec (limit-order) grids: Exec[0] is token0's (makers selling token0, filled by a
	// token0-out swap), Exec[1] token1's.
	Exec [2]ExecGrid
	// Loans are the two loan grids: Loans[0] the token0-borrowed loans' ticks, Loans[1] token1's.
	Loans [2]LoanGrid
	// Cells are Storage.flipCell entries, ascending by tick: every tick whose cell has shares, idle tokens or a pot.
	Cells []CellAt
	// ReadAt is the block the state was read at (or, after a simulated swap, the block that swap ran in).
	ReadAt Block
	// Tx is the transient storage of the transaction in progress: empty in a state read from the chain, carried
	// from one simulated swap to the next of the same transaction.
	Tx TxScratch `json:"-"`
}

// Block identifies a block by number and timestamp (block.timestamp).
type Block struct {
	Number    uint64
	Timestamp uint64
}

// Pair is the pair's own part of the storage, but the fields no swap reads.
type Pair struct {
	MakerFeeLentPips    uint32 // uint24
	MakerFeeNonLentPips uint32 // uint24

	Precision0            uint64
	Precision1            uint64
	BorrowLimitBps        uint16
	LendBorrowBps         uint16
	SwapFeeGamma          uint64
	SwapPriceToleranceBps uint16
	MaxFillTicks          uint16

	InvariantDAnn         uint64
	InvariantDGamma       uint64 // bit 63 is UniPoolPairRamp.CHECKPOINT_UNSOLVED
	LpSwapFeePips         uint32 // uint24
	LpSwapOutFeePips      uint32 // uint24
	ProtocolSwapFeePips   uint32 // uint24
	UtilizationFeeMaxPips uint32 // uint24
	UtilizationKinkBps    uint16

	FutureAnn        uint64
	FutureGamma      uint64
	FutureAGammaTime uint64
	PriceDecay       uint64

	PriceTimestamp     uint64 // uint40
	LastStepTimestamp  uint64 // uint40
	MaTime             uint64 // uint48
	AllowedExtraProfit uint64
	AdjustmentStep     uint64

	InitialAnn        uint64
	InitialGamma      uint64
	InitialAGammaTime uint64

	PriceScale   uint256.Int
	InvariantD   uint256.Int
	PriceOracle  uint256.Int
	LastPrices   uint256.Int
	XcpProfit    uint256.Int
	VirtualPrice uint256.Int
	PriceBuy     uint256.Int
	PriceSell    uint256.Int

	MinTokenAmount0 uint256.Int // uint128
	MinTokenAmount1 uint256.Int // uint128

	LastUpdateTimestamp uint64
	PausedMask          uint64
	TickGrid            TickGrid

	LpSupply        uint256.Int
	SurplusAdvance0 uint256.Int // uint128
	SurplusAdvance1 uint256.Int // uint128
}

// TickGrid is the pair's packed TickGrid (UniPoolTypes, TickMath._buildGrid), unpacked.
type TickGrid struct {
	LnBase    uint64
	MinTick   int32 // int24
	MaxTick   int32 // int24
	RangeSize uint16
}

// Token is one side's TokenStorage, but the fields no swap reads, and the pair's balance of the token.
type Token struct {
	TokenAddress            common.Address
	ProtocolInterestFeePips uint32 // uint24
	OptimalPointBps         uint16
	LendFactorBps           uint32
	InterestRateBaseBps     uint32
	InterestRateOptimalBps  uint32
	InterestRateAddBps      uint32
	LowestTick              int32 // int24; int24.max while the side has no loan

	PricingReserve          uint256.Int // uint128
	SurplusAdvanced         bool
	ProtocolFeesAccumulated uint256.Int // uint128
	UnrealizedInterestCut   uint256.Int // uint128
	InterestMultiplier      uint256.Int // uint184
	InterestCutFraction     uint256.Int // uint72
	ScaledBorrow            uint256.Int
	TotalBorrowed           uint256.Int // uint128
	FrontedYield            uint256.Int // int128, two's-complement word
	SupplyIndex             uint256.Int
	ReserveDustFraction     uint256.Int // uint96
	TotalSupplyShares       uint256.Int // uint160
	ReserveShares           uint256.Int // uint128
	ReserveDust             uint256.Int // uint128
	SupplyBalance           uint256.Int // uint128
	LentCollatTotal         uint256.Int // uint128
	CollateralBalance       uint256.Int // uint128
	LentOrderTotal          uint256.Int // uint128
	OrderBalance            uint256.Int // uint128
	FillClaimsOwed          uint256.Int

	// BalanceOf is tokenAddress.balanceOf(pair): the wall delivery budgets read it.
	BalanceOf uint256.Int
}

// ExecGrid is one side's exec grid: TokenStorage.execTick, execTickDead, execVersions and execBitmap.
type ExecGrid struct {
	// Ticks are ascending by tick: every tick whose execBitmap bit is set, every tick of a cell (a fill can flip a
	// cell's proceeds onto a side where its tick is empty, and needs that side's version legs), and every tick whose
	// version legs or current-version bucket words are not zero (a sub-bucket a fill consumed whole keeps its bumped
	// version after the bit clears; an order placed there later joins it).
	Ticks []ExecTick

	owned bool // see own
}

// own gives a swap a copy of the ticks it may write: the state it started from keeps the ones it shares.
func (g *ExecGrid) own() {
	if !g.owned {
		g.Ticks, g.owned = append(make([]ExecTick, 0, len(g.Ticks)+4), g.Ticks...), true
	}
}

// ExecTick is one tick of an exec grid: its bitmap bit and both sub-buckets at their current versions. A bucket at
// an older version (the slot a close parked for its makers) is not here: no swap reads it.
type ExecTick struct {
	Tick      int32     // int24
	Populated bool      `json:",omitzero"` // the execBitmap bit
	Lent      SubBucket `json:",omitzero"`
	Dead      SubBucket `json:",omitzero"`
}

// SubBucket is one exec sub-bucket: its leg of the execVersions word (UniPoolPairExecVersions) and the ExecBucket
// stored at TickId(tick, version) in execTick (lent) or execTickDead (non-lent). Bucket holds the raw storage
// words, not the getExecBucket view: a FRESH slot's words stay unwritten and its tag stands for them, which only
// the raw words keep.
type SubBucket struct {
	Version uint64     `json:",omitzero"` // 60 bits
	Tag     uint8      `json:",omitzero"` // 4 bits
	Bucket  ExecBucket `json:",omitzero"`
}

// ExecBucket is UniPoolTypes.ExecBucket, raw storage words.
type ExecBucket struct {
	OrderNormShares         uint256.Int `json:",omitzero"`
	RemainingFactor         uint256.Int `json:",omitzero"` // uint128
	Count                   uint64      `json:",omitzero"`
	Scale                   uint64      `json:",omitzero"`
	OutputOwed              uint256.Int `json:",omitzero"`
	FilledYieldValue        uint256.Int `json:",omitzero"` // bit 255 is UniPoolPairSlot.PARKED
	OrderFixedNorm          uint256.Int `json:",omitzero"`
	RestingShares           uint256.Int `json:",omitzero"`
	OrderYieldPrincipalNorm uint256.Int `json:",omitzero"`
	PotNorm                 uint256.Int `json:",omitzero"`
	YieldFillAcc            uint256.Int `json:",omitzero"`
}

// LoanGrid is one side's loan grid: TokenStorage.tick, tickVersion and tickBitmap.
type LoanGrid struct {
	// Ticks are ascending by tick: every tick whose tickBitmap bit is set, or whose version or TickData at that
	// version is not zero (a liquidation bumps a settled tick's version and clears its bit; the next borrow there
	// joins that version).
	Ticks []LoanTick

	owned bool // see own
}

// own gives a swap a copy of the ticks it may write.
func (g *LoanGrid) own() {
	if !g.owned {
		g.Ticks, g.owned = slices.Clone(g.Ticks), true
	}
}

// LoanTick is one loan tick at its current version.
type LoanTick struct {
	Tick      int32    // int24
	Populated bool     `json:",omitzero"` // the tickBitmap bit
	Version   uint64   `json:",omitzero"` // tickVersion (uint232 in storage; a loader refuses one past 2^64)
	Data      TickData `json:",omitzero"`
}

// TickData is UniPoolTypes.TickData.
type TickData struct {
	Loans            uint64      `json:",omitzero"`
	ScaledDebt       uint256.Int `json:",omitzero"` // uint192
	Amount           uint256.Int `json:",omitzero"` // uint128
	Collateral       uint256.Int `json:",omitzero"` // uint128
	LentCollateral   uint256.Int `json:",omitzero"` // uint128
	CollateralShares uint256.Int `json:",omitzero"` // uint128
}

// CellAt is one Storage.flipCell entry.
type CellAt struct {
	Tick int32 // int24
	Cell FlipCell
}

// FlipCell is UniPoolTypes.FlipCell.
type FlipCell struct {
	Idle0 uint256.Int `json:",omitzero"` // uint128
	Idle1 uint256.Int `json:",omitzero"` // uint128
}

// TxScratch is the pair's transient storage that one call of a transaction leaves to the next: the spot cache, the
// preamble's parked verdict and the debt-booked marks. A route's swaps on the same pair share it.
type TxScratch struct {
	SpotCache  SpotCache
	Parked     [2]bool
	DebtBooked [2]bool
}

// SpotCache is the transaction's one-entry solve cache. The contract keys it by keccak256(value0, value1, ann,
// gamma); the port keeps the preimage, which hits exactly when the hash does.
type SpotCache struct {
	Set                        bool
	Value0, Value1, Ann, Gamma uint256.Int
	Status                     curve.Priceability
	D, LiveSpotWad             uint256.Int
}
