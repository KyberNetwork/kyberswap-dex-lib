package unipoolv3

import (
	"slices"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/curve"
)

// State is everything a swap of the pinned implementation reads or writes, for one pair: the pair's ERC-7201
// storage (IUniPoolPairCore.Storage) restricted to what the swap path touches, both tokens' balanceOf(pair), the
// block it was read at, and the transient storage of the transaction in progress. It carries every slot a later
// swap can read, in the same transaction or after any other call: the grids hold every tick whose storage is not
// zero. The two slots a swap writes and no swap ever reads (a bucket below its leg's current version, execScaleAcc)
// are left out.
//
// Field names are the Solidity storage names. Each integer field holds the storage value; a field narrower than
// 64 bits on chain is a Go integer, a wider one a uint256.Int, a signed wider one a uint256.Int holding its
// two's-complement EVM word. The reference cases carry the same fields under the same
// names; a case's state and a State are two spellings of one thing.
//
// A State holds no pointer: copying the struct and its slices is a deep copy (Clone).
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
	Tx TxScratch
}

// Address is a 20-byte account address.
type Address [20]byte

// Block identifies a block by number and timestamp (block.timestamp).
type Block struct {
	Number    uint64
	Timestamp uint64
}

// Pair is IUniPoolPairCore.Storage, its scalar fields: slots m+0 … m+21 of the
// ERC-7201 namespace UniPoolPair.storage.main, and the LP and surplus fields after the token sides. The mappings
// the swap reads are in State (Exec, Loans, Cells); those it never reads (orderBatch, loanBatch, supply0/1,
// nonceBitmap, liquidityPosition, execScaleAcc) are not modelled.
type Pair struct {
	Factory                  Address
	CapacityModel            Address
	MaxBorrowPerTickBps      uint32
	MaxBorrowPerTickRangeBps uint32
	LiquidationPenaltyBps    uint16
	TickBuffer               int16

	FeeCollector          Address
	BurnFeePips           uint32 // uint24
	MakerFeeLentPips      uint32 // uint24
	MakerFeeNonLentPips   uint32 // uint24
	ProtocolFeeThresholds uint32 // uint24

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
	MinFillTicks          uint16

	FutureAnn        uint64
	FutureGamma      uint64
	FutureAGammaTime uint64
	PriceDecay       uint64

	PriceTimestamp     uint64 // uint40
	LastStepTimestamp  uint64 // uint40
	MaTime             uint64 // uint48
	AllowedExtraProfit uint64
	AdjustmentStep     uint64

	InitialAnn         uint64
	InitialGamma       uint64
	InitialAGammaTime  uint64
	LentOrderFactorBps uint32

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
	NextOrderID     uint256.Int

	LastUpdateTimestamp uint64
	PausedMask          uint64
	TickGrid            TickGrid

	NextLoanID uint256.Int

	LockedLiquidity uint256.Int // uint96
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

// Token is one TokenStorage, its scalar fields (slots t+0 … t+12), plus the pair's
// balanceOf in that token. The mappings are in State (Exec, Loans).
type Token struct {
	TokenAddress            Address
	ProtocolLoanFeePips     uint32 // uint24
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
	SupplyPositionShares    uint256.Int // uint128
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
}

// ExecTick is one tick of an exec grid: its bitmap bit and both sub-buckets at their current versions. A bucket at
// an older version (the slot a close parked for its makers) is not here: no swap reads it.
type ExecTick struct {
	Tick      int32 // int24
	Populated bool  // the execBitmap bit
	Lent      SubBucket
	Dead      SubBucket
}

// SubBucket is one exec sub-bucket: its leg of the execVersions word (UniPoolPairExecVersions) and the ExecBucket
// stored at TickId(tick, version) in execTick (lent) or execTickDead (non-lent). Bucket holds the raw storage
// words, not the getExecBucket view: a FRESH slot's words stay unwritten and its tag stands for them, which only
// the raw words keep.
type SubBucket struct {
	Version uint64 // 60 bits
	Tag     uint8  // 4 bits
	Bucket  ExecBucket
}

// ExecBucket is UniPoolTypes.ExecBucket, raw storage words.
type ExecBucket struct {
	OrderNormShares         uint256.Int
	RemainingFactor         uint256.Int // uint128
	Count                   uint64
	Scale                   uint64
	OutputOwed              uint256.Int
	FilledYieldValue        uint256.Int // bit 255 is UniPoolPairSlot.PARKED
	OrderFixedNorm          uint256.Int
	RestingShares           uint256.Int
	OrderYieldPrincipalNorm uint256.Int
	PotNorm                 uint256.Int
	YieldFillAcc            uint256.Int
}

// LoanGrid is one side's loan grid: TokenStorage.tick, tickVersion and tickBitmap.
type LoanGrid struct {
	// Ticks are ascending by tick: every tick whose tickBitmap bit is set, or whose version or TickData at that
	// version is not zero (a liquidation bumps a settled tick's version and clears its bit; the next borrow there
	// joins that version).
	Ticks []LoanTick
}

// LoanTick is one loan tick at its current version.
type LoanTick struct {
	Tick      int32  // int24
	Populated bool   // the tickBitmap bit
	Version   uint64 // tickVersion (uint232 in storage; a loader refuses one past 2^64)
	Data      TickData
}

// TickData is UniPoolTypes.TickData.
type TickData struct {
	Loans            uint64
	ScaledDebt       uint256.Int // uint192
	Amount           uint256.Int // uint128
	Collateral       uint256.Int // uint128
	LentCollateral   uint256.Int // uint128
	CollateralShares uint256.Int // uint128
}

// CellAt is one Storage.flipCell entry.
type CellAt struct {
	Tick int32 // int24
	Cell FlipCell
}

// FlipCell is UniPoolTypes.FlipCell.
type FlipCell struct {
	TotalShares uint256.Int // uint128
	Generation  uint64
	Idle0       uint256.Int // uint128
	Idle1       uint256.Int // uint128
}

// TxScratch is the pair's transient storage that one call of a transaction leaves to the next: the spot cache
// (UniPoolPairPriceEma, SPOT_CACHE_*_TSLOT), the preamble's parked verdict (UniPoolPairUtils.PARKED_TSLOT), the
// debt-booked marks (UniPoolPairUtils.DEBT_BOOKED_TSLOT) and the flash loan outstanding
// (UniPoolPairUtils.FLASH_OUT_TOKEN_TSLOT, FLASH_OUT_AMOUNT_TSLOT). The chain clears it when the transaction ends; so
// does EndTransaction.
type TxScratch struct {
	SpotCache  SpotCache
	Parked     [2]bool
	DebtBooked [2]bool
	Flash      FlashOut
}

// FlashOut is the pair's own flash loan in progress (UniPoolPairFlash.flashLoan, UniPoolPairFlash): the
// token and principal its callback holds. A swap run inside that callback (the callback holds no reentrancy lock,
// UniPoolPairFlash) reads it in every wall delivery budget (UniPoolPairClaim._backingBalance,
// UniPoolPairClaim: balanceOf plus the amount when the token matches). Zero outside a flash.
type FlashOut struct {
	Token  Address
	Amount uint256.Int
}

// SpotCache is the transaction's one-entry solve cache. The contract keys it by keccak256(value0, value1, ann,
// gamma); the port keeps the preimage, which hits exactly when the hash does.
type SpotCache struct {
	Set                        bool
	Value0, Value1, Ann, Gamma uint256.Int
	Status                     curve.Priceability
	D, LiveSpotWad             uint256.Int
}

// Clone returns a deep copy of s: no slice of the copy aliases one of s, and each slice of the copy is nil exactly
// when the one of s is (an empty grid stays empty, not nil).
func (s *State) Clone() State {
	c := *s
	for i := range c.Exec {
		c.Exec[i].Ticks = slices.Clone(s.Exec[i].Ticks)
	}
	for i := range c.Loans {
		c.Loans[i].Ticks = slices.Clone(s.Loans[i].Ticks)
	}
	c.Cells = slices.Clone(s.Cells)
	return c
}

// EndTransaction clears the transient storage, as the end of a transaction does on chain: the next simulated swap
// starts a new transaction.
func (s *State) EndTransaction() {
	s.Tx = TxScratch{}
}
