package curve

import (
	"testing"

	"github.com/holiman/uint256"
)

// The production regime: the live USDC/USDT pair at block 26531378 (A = 10 000, gamma = 0.1, both 6 decimals),
// read from the chain on 01/12/2026 (getCurveParams, getReserves, getPriceBand).
var prodCurve = State{
	Ann:        n("400000000"),
	Gamma:      n("100000000000000000"),
	PriceScale: n("999077518424654568"),
	D:          n("10459315437831300182765"),
	Precision0: n("1000000000000"),
	Precision1: n("1000000000000"),
	Reserve0:   n("5148676343"),
	Reserve1:   n("5315542648"),
}

// sink keeps the compiler from dropping a benchmarked call.
var sink uint256.Int

func BenchmarkTryGetD(b *testing.B) {
	x0, x1 := ValueBalances(&prodCurve)
	b.ReportAllocs()
	for b.Loop() {
		d, _ := TryGetD(&prodCurve.Ann, &prodCurve.Gamma, &x0, &x1)
		sink = d
	}
}

func BenchmarkTryGetDVerified(b *testing.B) {
	x0, x1 := ValueBalances(&prodCurve)
	b.ReportAllocs()
	for b.Loop() {
		d, _ := TryGetDVerified(&prodCurve.Ann, &prodCurve.Gamma, &x0, &x1, &prodCurve.D)
		sink = d
	}
}

// thousandUSDCValue is 1 000 USDC in the value unit: 1e9 raw units (6 decimals) times precision0 1e12.
var thousandUSDCValue = n("1000000000000000000000")

func BenchmarkTryGetY(b *testing.B) {
	// the USDT balance after 1 000 USDC in (coin 0): get_y at the IN side's post-swap value
	x0, _ := ValueBalances(&prodCurve)
	var x uint256.Int
	x.Add(&x0, &thousandUSDCValue)
	b.ReportAllocs()
	for b.Loop() {
		y, _ := TryGetY(&prodCurve.Ann, &prodCurve.Gamma, &x, &prodCurve.D)
		sink = y
	}
}

func BenchmarkTryGetYAnalytic(b *testing.B) {
	// as BenchmarkTryGetY, warm-started from the Cardano root
	x0, _ := ValueBalances(&prodCurve)
	var x uint256.Int
	x.Add(&x0, &thousandUSDCValue)
	b.ReportAllocs()
	for b.Loop() {
		y, _ := TryGetYAnalytic(&prodCurve.Ann, &prodCurve.Gamma, &x, &prodCurve.D)
		sink = y
	}
}

func BenchmarkGetP(b *testing.B) {
	x0, x1 := ValueBalances(&prodCurve)
	b.ReportAllocs()
	for b.Loop() {
		sink = GetP(&prodCurve.Ann, &prodCurve.Gamma, &x0, &x1, &prodCurve.D)
	}
}

func BenchmarkTryGetDy(b *testing.B) {
	dx := uint256.NewInt(1_000_000_000) // 1 000 USDT in, USDC out
	b.ReportAllocs()
	for b.Loop() {
		dy, _ := TryGetDy(&prodCurve, 1, 0, dx)
		sink = dy
	}
}

func BenchmarkTryGetDyOn(b *testing.B) {
	dx := uint256.NewInt(1_000_000_000)
	d, _ := TrySolveReserveD(&prodCurve)
	b.ReportAllocs()
	for b.Loop() {
		dy, _ := TryGetDyOn(&prodCurve, 1, 0, dx, &d)
		sink = dy
	}
}

func BenchmarkTryGetDx(b *testing.B) {
	dy := uint256.NewInt(999_000_000) // 999 USDC out
	b.ReportAllocs()
	for b.Loop() {
		dx, _ := TryGetDx(&prodCurve, 1, 0, dy, &zero)
		sink = dx
	}
}

func BenchmarkGetDynamicFeePips(b *testing.B) {
	dx := uint256.NewInt(1_000_000_000)
	mid, out, fg := uint256.NewInt(1000), uint256.NewInt(10_000), uint256.NewInt(2_000_000_000_000_000)
	b.ReportAllocs()
	for b.Loop() {
		sink = GetDynamicFeePips(&prodCurve, 1, dx, mid, out, fg)
	}
}

// BenchmarkExecutionBasisInactive is the basis of a collapsed band (the live pair's): a raw copy after the
// priceability probe, the common case.
func BenchmarkExecutionBasisInactive(b *testing.B) {
	band := n("999075955818115796")
	b.ReportAllocs()
	for b.Loop() {
		st := ExecutionBasis(&prodCurve, true, &band, &band)
		sink = st.Reserve0
	}
}

// BenchmarkExecutionBasisDisplaced is the basis at a band displaced 20 bp below the spot (a token0-out swap after
// a move): the two-tier reconstruction runs.
func BenchmarkExecutionBasisDisplaced(b *testing.B) {
	buy := n("1001074107729751938")
	sell := n("997077804906479564")
	b.ReportAllocs()
	for b.Loop() {
		st := ExecutionBasis(&prodCurve, true, &buy, &sell)
		sink = st.Reserve0
	}
}

func BenchmarkTryFastReconstruct(b *testing.B) {
	x0, x1 := ValueBalances(&prodCurve)
	var uWarm uint256.Int
	uWarm.Mul(&x0, &x1)
	target := n("997000000000000000")
	b.ReportAllocs()
	for b.Loop() {
		_, x, _, _ := TryFastReconstruct(&prodCurve.Ann, &prodCurve.Gamma, &prodCurve.D, &target, false, &uWarm)
		sink = x
	}
}

func BenchmarkTryReconstructForDebt(b *testing.B) {
	target := n("997000000000000000")
	b.ReportAllocs()
	for b.Loop() {
		_, x, _ := TryReconstructForDebt(&prodCurve.Ann, &prodCurve.Gamma, &prodCurve.D, &target)
		sink = x
	}
}

func BenchmarkCurrentAGammaAndD(b *testing.B) {
	r := Ramp{InitialAnn: 40_000_000, InitialGamma: 100_000_000_000_000_000, InitialTime: 1_796_000_000,
		FutureAnn: 400_000_000, FutureGamma: 10_000_000_000_000_000, FutureTime: 1_796_000_000 + 7*86_400}
	c := Checkpoint{D: prodCurve.D, Ann: 40_000_000, Gamma: 100_000_000_000_000_000}
	res := CommittedReserves{Reserve0: prodCurve.Reserve0, Reserve1: prodCurve.Reserve1, Precision0: 1e12, Precision1: 1e12, PriceScale: prodCurve.PriceScale}
	b.ReportAllocs()
	for b.Loop() {
		_, _, d := CurrentAGammaAndD(r, 1_796_000_000+3*86_400, &c, &res)
		sink = d
	}
}
