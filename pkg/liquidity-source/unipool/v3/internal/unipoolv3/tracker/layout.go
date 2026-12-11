package tracker

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3/tickmath"
)

// The storage layout solc reports for the deployed pair.

// Members' slots from their struct's first, and structs' sizes.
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
	bitmapSlotTop         = 1    // UniPoolBitmap.Bitmap.top
	bitmapSlotMid         = 2    // UniPoolBitmap.Bitmap.mid
	bucketWords           = 9    // struct ExecBucket
	tickDataWords         = 3    // struct TickData
	cellIdleSlot          = 1    // FlipCell.idle0 and idle1, from the struct's first slot
)

// pairSlots are the slots of struct IUniPoolPairCore.Storage the State carries, relative to its first slot.
var pairSlots = [...]uint64{2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 19, 1097, 1100}

// decodePair decodes struct IUniPoolPairCore.Storage from its raw words: w(k) is the word at its first slot + k.
func decodePair(w func(uint64) *uint256.Int, p *unipoolv3.Pair) {
	p.MakerFeeLentPips = uint32(integer(w(2), 23, 3))
	p.MakerFeeNonLentPips = uint32(integer(w(2), 26, 3))
	p.Precision0 = integer(w(3), 0, 8)
	p.Precision1 = integer(w(3), 8, 8)
	p.BorrowLimitBps = uint16(integer(w(3), 16, 2))
	p.LendBorrowBps = uint16(integer(w(3), 18, 2))
	p.SwapFeeGamma = integer(w(3), 20, 8)
	p.SwapPriceToleranceBps = uint16(integer(w(3), 28, 2))
	p.MaxFillTicks = uint16(integer(w(3), 30, 2))
	p.InvariantDAnn = integer(w(4), 0, 8)
	p.InvariantDGamma = integer(w(4), 8, 8)
	p.LpSwapFeePips = uint32(integer(w(4), 16, 3))
	p.LpSwapOutFeePips = uint32(integer(w(4), 19, 3))
	p.ProtocolSwapFeePips = uint32(integer(w(4), 22, 3))
	p.UtilizationFeeMaxPips = uint32(integer(w(4), 25, 3))
	p.UtilizationKinkBps = uint16(integer(w(4), 28, 2))
	p.FutureAnn = integer(w(5), 0, 8)
	p.FutureGamma = integer(w(5), 8, 8)
	p.FutureAGammaTime = integer(w(5), 16, 8)
	p.PriceDecay = integer(w(5), 24, 8)
	p.PriceTimestamp = integer(w(6), 0, 5)
	p.LastStepTimestamp = integer(w(6), 5, 5)
	p.MaTime = integer(w(6), 10, 6)
	p.AllowedExtraProfit = integer(w(6), 16, 8)
	p.AdjustmentStep = integer(w(6), 24, 8)
	p.InitialAnn = integer(w(7), 0, 8)
	p.InitialGamma = integer(w(7), 8, 8)
	p.InitialAGammaTime = integer(w(7), 16, 8)
	p.PriceScale = field(w(8), 0, 32)
	p.InvariantD = field(w(9), 0, 32)
	p.PriceOracle = field(w(10), 0, 32)
	p.LastPrices = field(w(11), 0, 32)
	p.XcpProfit = field(w(12), 0, 32)
	p.VirtualPrice = field(w(13), 0, 32)
	p.PriceBuy = field(w(14), 0, 32)
	p.PriceSell = field(w(15), 0, 32)
	p.MinTokenAmount0 = field(w(16), 0, 16)
	p.MinTokenAmount1 = field(w(16), 16, 16)
	p.LastUpdateTimestamp = integer(w(19), 0, 8)
	p.PausedMask = integer(w(19), 8, 8)
	p.TickGrid = tickmath.Grid{LnBase: integer(w(19), 16, 8), MinTick: int24(w(19), 24), MaxTick: int24(w(19), 27)}
	p.LpSupply = field(w(1097), 0, 32)
	p.SurplusAdvance0 = field(w(1100), 0, 16)
	p.SurplusAdvance1 = field(w(1100), 16, 16)
}

// tokenSlots are the slots of struct TokenStorage the State carries, relative to its first slot.
var tokenSlots = [...]uint64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}

// decodeToken decodes struct TokenStorage from its raw words: w(k) is the word at its first slot + k.
func decodeToken(w func(uint64) *uint256.Int, t *unipoolv3.Token) {
	t.TokenAddress = wordAddress(w(0))
	t.ProtocolInterestFeePips = uint32(integer(w(0), 23, 3))
	t.OptimalPointBps = uint16(integer(w(0), 26, 2))
	t.LendFactorBps = uint32(integer(w(0), 28, 4))
	t.InterestRateBaseBps = uint32(integer(w(1), 0, 4))
	t.InterestRateOptimalBps = uint32(integer(w(1), 4, 4))
	t.InterestRateAddBps = uint32(integer(w(1), 8, 4))
	t.PricingReserve = field(w(1), 15, 16)
	t.SurplusAdvanced = integer(w(1), 31, 1) != 0
	t.ProtocolFeesAccumulated = field(w(2), 0, 16)
	t.UnrealizedInterestCut = field(w(2), 16, 16)
	t.InterestMultiplier = field(w(3), 0, 23)
	t.InterestCutFraction = field(w(3), 23, 9)
	t.ScaledBorrow = field(w(4), 0, 32)
	t.TotalBorrowed = field(w(5), 0, 16)
	t.FrontedYield = signed(w(5), 16, 16)
	t.SupplyIndex = field(w(6), 0, 32)
	t.ReserveDustFraction = field(w(7), 0, 12)
	t.TotalSupplyShares = field(w(7), 12, 20)
	t.ReserveShares = field(w(8), 0, 16)
	t.ReserveDust = field(w(8), 16, 16)
	t.SupplyBalance = field(w(9), 0, 16)
	t.LentCollatTotal = field(w(10), 0, 16)
	t.CollateralBalance = field(w(10), 16, 16)
	t.LentOrderTotal = field(w(11), 0, 16)
	t.OrderBalance = field(w(11), 16, 16)
	t.FillClaimsOwed = field(w(12), 0, 32)
}

// decodeBucket decodes struct ExecBucket from its raw words: w(k) is the word at its first slot + k.
func decodeBucket(w func(uint64) *uint256.Int, b *unipoolv3.ExecBucket) {
	b.OrderNormShares = field(w(0), 0, 32)
	b.RemainingFactor = field(w(1), 0, 16)
	b.Count = integer(w(1), 16, 8)
	b.Scale = integer(w(1), 24, 8)
	b.OutputOwed = field(w(2), 0, 32)
	b.FilledYieldValue = field(w(3), 0, 32)
	b.OrderFixedNorm = field(w(4), 0, 32)
	b.RestingShares = field(w(5), 0, 32)
	b.OrderYieldPrincipalNorm = field(w(6), 0, 32)
	b.PotNorm = field(w(7), 0, 32)
	b.YieldFillAcc = field(w(8), 0, 32)
}

// decodeTickData decodes struct TickData from its raw words: w(k) is the word at its first slot + k.
func decodeTickData(w func(uint64) *uint256.Int, d *unipoolv3.TickData) {
	d.ScaledDebt = field(w(0), 8, 24)
	d.Amount = field(w(1), 0, 16)
	d.Collateral = field(w(1), 16, 16)
	d.LentCollateral = field(w(2), 0, 16)
	d.CollateralShares = field(w(2), 16, 16)
}

// decodeCell decodes struct FlipCell's idle legs from its raw words: w(k) is the word at its first slot + k.
func decodeCell(w func(uint64) *uint256.Int, c *unipoolv3.FlipCell) {
	c.Idle0 = field(w(cellIdleSlot), 0, 16)
	c.Idle1 = field(w(cellIdleSlot), 16, 16)
}
