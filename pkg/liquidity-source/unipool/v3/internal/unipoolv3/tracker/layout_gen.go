// Code generated from solc 0.8.38's storageLayout of IUniPoolPairCore.Storage and unipoolv3/state.go. DO NOT EDIT.

package tracker

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// The slots of the members the reader walks, relative to their struct's first slot, and the structs' sizes.
const (
	slotToken0            = 22   // IUniPoolPairCore.Storage.token0
	slotToken1            = 556  // IUniPoolPairCore.Storage.token1
	slotFlipCell          = 1092 // IUniPoolPairCore.Storage.flipCell
	tokenSlotTick         = 13   // TokenStorage.tick
	tokenSlotTickVersion  = 14   // TokenStorage.tickVersion
	tokenSlotTickBitmap   = 15   // TokenStorage.tickBitmap
	tokenSlotExecTick     = 273  // TokenStorage.execTick
	tokenSlotExecVersions = 274  // TokenStorage.execVersions
	tokenSlotExecBitmap   = 275  // TokenStorage.execBitmap
	tokenSlotExecTickDead = 533  // TokenStorage.execTickDead
	bitmapSlotMap         = 0    // UniPoolBitmap.Bitmap.map
	bitmapSlotTop         = 1    // UniPoolBitmap.Bitmap.top
	bitmapSlotMid         = 2    // UniPoolBitmap.Bitmap.mid
	versionsSlotLegs      = 0    // ExecVersionsSlot.legs
	bucketWords           = 9    // struct ExecBucket
	tickDataWords         = 3    // struct TickData
	cellWords             = 2    // struct FlipCell
	tokenWords            = 534  // struct TokenStorage
)

// pairSlots are the slots of struct IUniPoolPairCore.Storage the State carries, relative to its first slot.
var pairSlots = [...]uint64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 19, 20, 1096, 1097, 1100}

// decodePair decodes struct IUniPoolPairCore.Storage from its raw words: w(k) is the word at its first slot + k.
func decodePair(w func(uint64) *uint256.Int, p *unipoolv3.Pair) {
	p.Factory = wordAddress(w(0), 0)
	p.CapacityModel = wordAddress(w(1), 0)
	p.MaxBorrowPerTickBps = uint32(wordUint64(w(1), 20, 4))
	p.MaxBorrowPerTickRangeBps = uint32(wordUint64(w(1), 24, 4))
	p.LiquidationPenaltyBps = uint16(wordUint64(w(1), 28, 2))
	p.TickBuffer = int16(wordInt64(w(1), 30, 2))
	p.FeeCollector = wordAddress(w(2), 0)
	p.BurnFeePips = uint32(wordUint64(w(2), 20, 3))
	p.MakerFeeLentPips = uint32(wordUint64(w(2), 23, 3))
	p.MakerFeeNonLentPips = uint32(wordUint64(w(2), 26, 3))
	p.ProtocolFeeThresholds = uint32(wordUint64(w(2), 29, 3))
	p.Precision0 = uint64(wordUint64(w(3), 0, 8))
	p.Precision1 = uint64(wordUint64(w(3), 8, 8))
	p.BorrowLimitBps = uint16(wordUint64(w(3), 16, 2))
	p.LendBorrowBps = uint16(wordUint64(w(3), 18, 2))
	p.SwapFeeGamma = uint64(wordUint64(w(3), 20, 8))
	p.SwapPriceToleranceBps = uint16(wordUint64(w(3), 28, 2))
	p.MaxFillTicks = uint16(wordUint64(w(3), 30, 2))
	p.InvariantDAnn = uint64(wordUint64(w(4), 0, 8))
	p.InvariantDGamma = uint64(wordUint64(w(4), 8, 8))
	p.LpSwapFeePips = uint32(wordUint64(w(4), 16, 3))
	p.LpSwapOutFeePips = uint32(wordUint64(w(4), 19, 3))
	p.ProtocolSwapFeePips = uint32(wordUint64(w(4), 22, 3))
	p.UtilizationFeeMaxPips = uint32(wordUint64(w(4), 25, 3))
	p.UtilizationKinkBps = uint16(wordUint64(w(4), 28, 2))
	p.MinFillTicks = uint16(wordUint64(w(4), 30, 2))
	p.FutureAnn = uint64(wordUint64(w(5), 0, 8))
	p.FutureGamma = uint64(wordUint64(w(5), 8, 8))
	p.FutureAGammaTime = uint64(wordUint64(w(5), 16, 8))
	p.PriceDecay = uint64(wordUint64(w(5), 24, 8))
	p.PriceTimestamp = uint64(wordUint64(w(6), 0, 5))
	p.LastStepTimestamp = uint64(wordUint64(w(6), 5, 5))
	p.MaTime = uint64(wordUint64(w(6), 10, 6))
	p.AllowedExtraProfit = uint64(wordUint64(w(6), 16, 8))
	p.AdjustmentStep = uint64(wordUint64(w(6), 24, 8))
	p.InitialAnn = uint64(wordUint64(w(7), 0, 8))
	p.InitialGamma = uint64(wordUint64(w(7), 8, 8))
	p.InitialAGammaTime = uint64(wordUint64(w(7), 16, 8))
	p.LentOrderFactorBps = uint32(wordUint64(w(7), 24, 4))
	wordBig(&p.PriceScale, w(8), 0, 32)
	wordBig(&p.InvariantD, w(9), 0, 32)
	wordBig(&p.PriceOracle, w(10), 0, 32)
	wordBig(&p.LastPrices, w(11), 0, 32)
	wordBig(&p.XcpProfit, w(12), 0, 32)
	wordBig(&p.VirtualPrice, w(13), 0, 32)
	wordBig(&p.PriceBuy, w(14), 0, 32)
	wordBig(&p.PriceSell, w(15), 0, 32)
	wordBig(&p.MinTokenAmount0, w(16), 0, 16)
	wordBig(&p.MinTokenAmount1, w(16), 16, 16)
	wordBig(&p.NextOrderID, w(17), 0, 32)
	// orderBatch: not decoded here (no swap reads it)
	p.LastUpdateTimestamp = uint64(wordUint64(w(19), 0, 8))
	p.PausedMask = uint64(wordUint64(w(19), 8, 8))
	p.TickGrid = unpackTickGrid(wordUint128(w(19), 16, 16))
	wordBig(&p.NextLoanID, w(20), 0, 32)
	// loanBatch: not decoded here (no swap reads it)
	// token0: not decoded here (State.Token[0])
	// token1: not decoded here (State.Token[1])
	// supply0: not decoded here (no swap reads it)
	// supply1: not decoded here (no swap reads it)
	// flipCell: not decoded here (State.Cells)
	// nonceBitmap: not decoded here (no swap reads it)
	// supplyToken0: not decoded here (a satellite address)
	// supplyToken1: not decoded here (a satellite address)
	// lpToken: not decoded here (a satellite address)
	wordBig(&p.LockedLiquidity, w(1096), 20, 12)
	wordBig(&p.LpSupply, w(1097), 0, 32)
	// liquidityPosition: not decoded here (no swap reads it)
	// execScaleAcc: not decoded here
	wordBig(&p.SurplusAdvance0, w(1100), 0, 16)
	wordBig(&p.SurplusAdvance1, w(1100), 16, 16)
}

// tokenSlots are the slots of struct TokenStorage the State carries, relative to its first slot.
var tokenSlots = [...]uint64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}

// decodeToken decodes struct TokenStorage from its raw words: w(k) is the word at its first slot + k.
func decodeToken(w func(uint64) *uint256.Int, t *unipoolv3.Token) {
	t.TokenAddress = wordAddress(w(0), 0)
	t.ProtocolLoanFeePips = uint32(wordUint64(w(0), 20, 3))
	t.ProtocolInterestFeePips = uint32(wordUint64(w(0), 23, 3))
	t.OptimalPointBps = uint16(wordUint64(w(0), 26, 2))
	t.LendFactorBps = uint32(wordUint64(w(0), 28, 4))
	t.InterestRateBaseBps = uint32(wordUint64(w(1), 0, 4))
	t.InterestRateOptimalBps = uint32(wordUint64(w(1), 4, 4))
	t.InterestRateAddBps = uint32(wordUint64(w(1), 8, 4))
	t.LowestTick = int32(wordInt64(w(1), 12, 3))
	wordBig(&t.PricingReserve, w(1), 15, 16)
	t.SurplusAdvanced = wordBool(w(1), 31)
	wordBig(&t.ProtocolFeesAccumulated, w(2), 0, 16)
	wordBig(&t.UnrealizedInterestCut, w(2), 16, 16)
	wordBig(&t.InterestMultiplier, w(3), 0, 23)
	wordBig(&t.InterestCutFraction, w(3), 23, 9)
	wordBig(&t.ScaledBorrow, w(4), 0, 32)
	wordBig(&t.TotalBorrowed, w(5), 0, 16)
	wordSigned(&t.FrontedYield, w(5), 16, 16)
	wordBig(&t.SupplyIndex, w(6), 0, 32)
	wordBig(&t.ReserveDustFraction, w(7), 0, 12)
	wordBig(&t.TotalSupplyShares, w(7), 12, 20)
	wordBig(&t.ReserveShares, w(8), 0, 16)
	wordBig(&t.ReserveDust, w(8), 16, 16)
	wordBig(&t.SupplyBalance, w(9), 0, 16)
	wordBig(&t.SupplyPositionShares, w(9), 16, 16)
	wordBig(&t.LentCollatTotal, w(10), 0, 16)
	wordBig(&t.CollateralBalance, w(10), 16, 16)
	wordBig(&t.LentOrderTotal, w(11), 0, 16)
	wordBig(&t.OrderBalance, w(11), 16, 16)
	wordBig(&t.FillClaimsOwed, w(12), 0, 32)
	// tick: not decoded here (State.Loans)
	// tickVersion: not decoded here (State.Loans)
	// tickBitmap: not decoded here (State.Loans populated)
	// execTick: not decoded here (State.Exec)
	// execVersions: not decoded here (State.Exec)
	// execBitmap: not decoded here (State.Exec populated)
	// execTickDead: not decoded here (State.Exec)
}

// decodeBucket decodes struct ExecBucket from its raw words: w(k) is the word at its first slot + k.
func decodeBucket(w func(uint64) *uint256.Int, b *unipoolv3.ExecBucket) {
	wordBig(&b.OrderNormShares, w(0), 0, 32)
	wordBig(&b.RemainingFactor, w(1), 0, 16)
	b.Count = uint64(wordUint64(w(1), 16, 8))
	b.Scale = uint64(wordUint64(w(1), 24, 8))
	wordBig(&b.OutputOwed, w(2), 0, 32)
	wordBig(&b.FilledYieldValue, w(3), 0, 32)
	wordBig(&b.OrderFixedNorm, w(4), 0, 32)
	wordBig(&b.RestingShares, w(5), 0, 32)
	wordBig(&b.OrderYieldPrincipalNorm, w(6), 0, 32)
	wordBig(&b.PotNorm, w(7), 0, 32)
	wordBig(&b.YieldFillAcc, w(8), 0, 32)
}

// decodeTickData decodes struct TickData from its raw words: w(k) is the word at its first slot + k.
func decodeTickData(w func(uint64) *uint256.Int, d *unipoolv3.TickData) {
	d.Loans = uint64(wordUint64(w(0), 0, 8))
	wordBig(&d.ScaledDebt, w(0), 8, 24)
	wordBig(&d.Amount, w(1), 0, 16)
	wordBig(&d.Collateral, w(1), 16, 16)
	wordBig(&d.LentCollateral, w(2), 0, 16)
	wordBig(&d.CollateralShares, w(2), 16, 16)
}

// decodeCell decodes struct FlipCell from its raw words: w(k) is the word at its first slot + k.
func decodeCell(w func(uint64) *uint256.Int, c *unipoolv3.FlipCell) {
	wordBig(&c.TotalShares, w(0), 0, 16)
	c.Generation = uint64(wordUint64(w(0), 16, 8))
	wordBig(&c.Idle0, w(1), 0, 16)
	wordBig(&c.Idle1, w(1), 16, 16)
}
