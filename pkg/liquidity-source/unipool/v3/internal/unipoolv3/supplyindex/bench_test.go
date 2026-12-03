package supplyindex

import (
	"testing"

	"github.com/holiman/uint256"
)

// The preamble's functions on a side with debt: token0 of a fork state with loans due (supply index,
// multiplier, scaled debt, shares, banked fraction), its preamble's step to the multiplier the deployed updateState
// writes at elapsed 325. Every operand is read only; each result
// goes to a sink so the call is not optimised away.

var (
	benchL        = uint256.MustFromDecimal("1000000003083189649082134651")
	benchMOld     = uint256.MustFromDecimal("1000000111176208467617054298")
	benchMNew     = uint256.MustFromDecimal("1000000241354507892824798497")
	benchScaled   = uint256.MustFromDecimal("1016273900")
	benchShares   = uint256.MustFromDecimal("19838757013")
	benchReserve  = uint256.MustFromDecimal("13838633557")
	benchFraction = uint256.MustFromDecimal("871006848471268531023177686")
	benchCut      = uint256.MustFromDecimal("947821844989731121691")
	benchFee      = uint256.NewInt(150_000)
	benchZero     = new(uint256.Int)
	// an outflow past 2^128: FoldReserveOutflow's 512-bit branch
	benchHuge = uint256.MustFromDecimal("340282366920938463463374607431768211457")
)

var sinkA, sinkB, sinkC uint256.Int

func BenchmarkReserveValue(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		sinkA, sinkB = ReserveValue(benchReserve, benchL, benchZero, benchFraction)
	}
}

func BenchmarkFoldReserveInflow(b *testing.B) {
	amount := uint256.NewInt(1_000_017)
	b.ReportAllocs()
	for b.Loop() {
		sinkA, sinkB, sinkC = FoldReserveInflow(amount, benchZero, benchZero, benchFraction, benchL)
	}
}

func BenchmarkFoldReserveOutflow(b *testing.B) {
	amount := uint256.NewInt(999_983)
	b.ReportAllocs()
	for b.Loop() {
		sinkA, sinkB, sinkC = FoldReserveOutflow(amount, benchReserve, benchZero, benchFraction, benchL)
	}
}

func BenchmarkFoldReserveOutflowWide(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		sinkA, sinkB, sinkC = FoldReserveOutflow(benchHuge, benchHuge, benchZero, benchFraction, benchL)
	}
}

func BenchmarkUnrepresented(b *testing.B) {
	principal := uint256.NewInt(13_838_633_600)
	b.ReportAllocs()
	for b.Loop() {
		sinkA, sinkB = Unrepresented(principal, benchReserve, benchL)
	}
}

func BenchmarkAccrueSupplyIndex(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		sinkA, sinkB, sinkC = AccrueSupplyIndex(benchL, benchMOld, benchMNew, benchScaled, benchShares, benchFee, benchCut)
	}
}

func BenchmarkCapLentAccrual(b *testing.B) {
	step := uint256.NewInt(5_668_313_129_229_921_862)
	budget, lent := uint256.NewInt(6_000_000_000), uint256.NewInt(6_000_123_456)
	b.ReportAllocs()
	for b.Loop() {
		sinkA, sinkB, sinkC = CapLentAccrual(step, benchReserve, benchShares, budget, lent)
	}
}

func BenchmarkAggregateDebt(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		sinkA = AggregateDebt(benchScaled, benchMNew)
	}
}

func BenchmarkBookInterestCut(b *testing.B) {
	pot, cut, step := uint256.NewInt(25_156), uint256.NewInt(16), uint256.NewInt(20)
	b.ReportAllocs()
	for b.Loop() {
		sinkA, sinkB = BookInterestCut(pot, cut, step)
	}
}

func BenchmarkSplitInterestCut(b *testing.B) {
	cut, before, after := uint256.NewInt(36), uint256.NewInt(245_317), uint256.NewInt(122_659)
	b.ReportAllocs()
	for b.Loop() {
		sinkA, sinkB = SplitInterestCut(cut, before, after)
	}
}

func BenchmarkLpPricingBasis(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		sinkA = LpPricingBasis(benchReserve, benchL, benchZero, benchFraction)
	}
}
