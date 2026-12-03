package tickmath

import (
	"testing"

	"github.com/holiman/uint256"
)

// The production pair's grid (getTickGrid() at Ethereum block 26531378: lnBase 19 999 800 002 667, ticks
// [−1 531 352, 6 765 297], range 50; TestDeployedGridViews reads it).
var prodGrid = Grid{LnBase: 19_999_800_002_667, MinTick: -1_531_352, MaxTick: 6_765_297, RangeSize: 50}

var sinkTick int32
var sinkWord uint256.Int

func BenchmarkPriceAtTick(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		sinkWord = PriceAtTick(-47, prodGrid)
	}
}

func BenchmarkTickAtPrice(b *testing.B) {
	price := uint256.NewInt(999_075_955_818_115_796)
	b.ReportAllocs()
	for b.Loop() {
		sinkTick = TickAtPrice(price, true, prodGrid)
	}
}

func BenchmarkTickAtPriceAdjusted(b *testing.B) {
	price := uint256.NewInt(999_075_955_818_115_796)
	m := uint256.MustFromDecimal("1000317459205301772984162117")
	y := uint256.MustFromDecimal("1000000000000000000000000000")
	b.ReportAllocs()
	for b.Loop() {
		sinkTick = TickAtPriceAdjusted(price, m, y, false, prodGrid)
	}
}
