package tracker

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
)

// The storage layout solc reports for the deployed pair.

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
)

// pairSlots are the slots of struct IUniPoolPairCore.Storage the State carries, relative to its first slot.
var pairSlots = [...]uint64{2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 19, 1097, 1100}

// decodePair decodes struct IUniPoolPairCore.Storage from its raw words: w(k) is the word at its first slot + k.
func decodePair(w func(uint64) *uint256.Int, p *unipoolv3.Pair) {
	p.MakerFeeLentPips = uint32(wordUint64(w(2), 23, 3))
	p.MakerFeeNonLentPips = uint32(wordUint64(w(2), 26, 3))
	p.Precision0 = wordUint64(w(3), 0, 8)
	p.Precision1 = wordUint64(w(3), 8, 8)
	p.BorrowLimitBps = uint16(wordUint64(w(3), 16, 2))
	p.LendBorrowBps = uint16(wordUint64(w(3), 18, 2))
	p.SwapFeeGamma = wordUint64(w(3), 20, 8)
	p.SwapPriceToleranceBps = uint16(wordUint64(w(3), 28, 2))
	p.MaxFillTicks = uint16(wordUint64(w(3), 30, 2))
	p.InvariantDAnn = wordUint64(w(4), 0, 8)
	p.InvariantDGamma = wordUint64(w(4), 8, 8)
	p.LpSwapFeePips = uint32(wordUint64(w(4), 16, 3))
	p.LpSwapOutFeePips = uint32(wordUint64(w(4), 19, 3))
	p.ProtocolSwapFeePips = uint32(wordUint64(w(4), 22, 3))
	p.UtilizationFeeMaxPips = uint32(wordUint64(w(4), 25, 3))
	p.UtilizationKinkBps = uint16(wordUint64(w(4), 28, 2))
	p.FutureAnn = wordUint64(w(5), 0, 8)
	p.FutureGamma = wordUint64(w(5), 8, 8)
	p.FutureAGammaTime = wordUint64(w(5), 16, 8)
	p.PriceDecay = wordUint64(w(5), 24, 8)
	p.PriceTimestamp = wordUint64(w(6), 0, 5)
	p.LastStepTimestamp = wordUint64(w(6), 5, 5)
	p.MaTime = wordUint64(w(6), 10, 6)
	p.AllowedExtraProfit = wordUint64(w(6), 16, 8)
	p.AdjustmentStep = wordUint64(w(6), 24, 8)
	p.InitialAnn = wordUint64(w(7), 0, 8)
	p.InitialGamma = wordUint64(w(7), 8, 8)
	p.InitialAGammaTime = wordUint64(w(7), 16, 8)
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
	p.LastUpdateTimestamp = wordUint64(w(19), 0, 8)
	p.PausedMask = wordUint64(w(19), 8, 8)
	p.TickGrid = unpackTickGrid(wordUint128(w(19), 16, 16))
	wordBig(&p.LpSupply, w(1097), 0, 32)
	wordBig(&p.SurplusAdvance0, w(1100), 0, 16)
	wordBig(&p.SurplusAdvance1, w(1100), 16, 16)
}

// tokenSlots are the slots of struct TokenStorage the State carries, relative to its first slot.
var tokenSlots = [...]uint64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}

// decodeToken decodes struct TokenStorage from its raw words: w(k) is the word at its first slot + k.
func decodeToken(w func(uint64) *uint256.Int, t *unipoolv3.Token) {
	t.TokenAddress = wordAddress(w(0), 0)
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
	wordBig(&t.LentCollatTotal, w(10), 0, 16)
	wordBig(&t.CollateralBalance, w(10), 16, 16)
	wordBig(&t.LentOrderTotal, w(11), 0, 16)
	wordBig(&t.OrderBalance, w(11), 16, 16)
	wordBig(&t.FillClaimsOwed, w(12), 0, 32)
}

// decodeBucket decodes struct ExecBucket from its raw words: w(k) is the word at its first slot + k.
func decodeBucket(w func(uint64) *uint256.Int, b *unipoolv3.ExecBucket) {
	wordBig(&b.OrderNormShares, w(0), 0, 32)
	wordBig(&b.RemainingFactor, w(1), 0, 16)
	b.Count = wordUint64(w(1), 16, 8)
	b.Scale = wordUint64(w(1), 24, 8)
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
	d.Loans = wordUint64(w(0), 0, 8)
	wordBig(&d.ScaledDebt, w(0), 8, 24)
	wordBig(&d.Amount, w(1), 0, 16)
	wordBig(&d.Collateral, w(1), 16, 16)
	wordBig(&d.LentCollateral, w(2), 0, 16)
	wordBig(&d.CollateralShares, w(2), 16, 16)
}

// decodeCell decodes struct FlipCell from its raw words: w(k) is the word at its first slot + k.
func decodeCell(w func(uint64) *uint256.Int, c *unipoolv3.FlipCell) {
	wordBig(&c.Idle0, w(1), 0, 16)
	wordBig(&c.Idle1, w(1), 16, 16)
}
