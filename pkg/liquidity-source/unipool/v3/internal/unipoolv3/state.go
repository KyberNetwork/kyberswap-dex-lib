package unipoolv3

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tickmath"
)

// State is all a swap reads of one pair: its storage (IUniPoolPairCore.Storage), both tokens' balanceOf(pair) and the
// transient storage of the transaction in progress. It stays whole through any number of swaps.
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
	// Cells are Storage.flipCell entries, ascending by tick: the cells holding idle tokens at the ticks set in either
	// side's limit-order bitmap, the only ones a fill flips into.
	Cells []CellAt
	// ReadAt is the block the state was read at (or, after a simulated swap, the block that swap ran in).
	ReadAt Block
	// Tx is empty in a state read from the chain.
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
	TickGrid            tickmath.Grid

	LpSupply        uint256.Int
	SurplusAdvance0 uint256.Int // uint128
	SurplusAdvance1 uint256.Int // uint128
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
	// Ticks are ascending by tick: the ticks set in either side's bitmap and the ticks sharing their version words, each
	// where its bitmap bit is set or its tags or buckets are not zero (a fill flips an order's proceeds onto the other
	// side at the same tick, where its bit can be clear). No swap walks a tick whose bits are both clear.
	Ticks []ExecTick

	owned bool // Ticks are the running swap's own copy (edit)
}

// ExecTick is one tick of an exec grid: its bitmap bit and both sub-buckets at their current versions. A bucket at
// an older version (the slot a close keeps for its makers) is not here: no swap reads it.
type ExecTick struct {
	Tick      int32     // int24
	Populated bool      `json:",omitzero"` // its bitmap bit
	Lent      SubBucket `json:",omitzero"`
	Dead      SubBucket `json:",omitzero"`
}

// SubBucket is one exec sub-bucket: its leg of the execVersions word (UniPoolPairExecVersions) and its ExecBucket at
// that version, in execTick (lent) or execTickDead (non-lent). Bucket holds the raw storage words: a FRESH slot's stay
// unwritten and its tag stands for them.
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

// LoanGrid is one side's loans: TokenStorage.tick at the ticks whose tickBitmap bit is set, ascending.
type LoanGrid []LoanTick

// LoanTick is one tick's loans.
type LoanTick struct {
	Tick int32 // int24
	Data TickData
}

// TickData is UniPoolTypes.TickData.
type TickData struct {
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

// FlipCell is UniPoolTypes.FlipCell, but the shares and generation no swap reads.
type FlipCell struct {
	Idle0 uint256.Int `json:",omitzero"` // uint128
	Idle1 uint256.Int `json:",omitzero"` // uint128
}

// TxScratch is the pair's transient storage that one swap of a transaction leaves to the next: the spot cache and the
// preamble's parked verdict. A route's swaps on the same pair share it.
type TxScratch struct {
	SpotCache SpotCache
	Parked    [2]bool
}

// SpotCache is the transaction's one-entry solve cache.
type SpotCache struct {
	Key            SpotKey
	Status         curve.Priceability
	D, LiveSpotWad uint256.Int
}

// SpotKey is the complete input of a cached solve. The contract keeps its hash, equal exactly when the inputs are, and an
// empty cache holds a zero hash: Set false.
type SpotKey struct {
	Set                        bool
	Value0, Value1, Ann, Gamma uint256.Int
}
