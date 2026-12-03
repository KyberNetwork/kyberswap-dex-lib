package curve

import (
	"testing"

	"github.com/holiman/uint256"
)

// Curve vectors emitted by the contract, re-asserted on the port:
//   - preprodCurve and its getDy outputs: the quoter of an Arbitrum test pair (ann 4e6, gamma 1e16, precision 1);
//   - getDVectors: CryptoSwapMath._tryGetD of earlier sources, run by forge;
//   - lowScaleDxVectors: the deployed CryptoSwapMath.tryGetDx on Ethereum, by eth_call.
// The unit vectors prove the same functions against the deployed bytecode; these stay as the port's first,
// independent check.

func n(s string) uint256.Int { return *uint256.MustFromDecimal(s) }

var preprodCurve = State{
	Ann:        n("4000000"),
	Gamma:      n("10000000000000000"),
	PriceScale: n("1002000000000000000"),
	D:          n("200903992401470486957793"),
	Precision0: n("1"),
	Precision1: n("1"),
	Reserve0:   n("109078677754618215430509"),
	Reserve1:   n("91652942626146725533271"),
}

func TestTSVectorsPreprodCurve(t *testing.T) {
	d, ok := TrySolveReserveD(&preprodCurve)
	if !ok || !d.Eq(&preprodCurve.D) {
		t.Fatalf("trySolveReserveD = (%s, %v), want (%s, true)", d.Dec(), ok, preprodCurve.D.Dec())
	}
	x0, x1 := ValueBalances(&preprodCurve)
	p := GetP(&preprodCurve.Ann, &preprodCurve.Gamma, &x0, &x1, &preprodCurve.D)
	spot := SpotFromGetP(&p, &preprodCurve.PriceScale, false)
	if want := n("1006650334488063309"); !spot.Eq(&want) {
		t.Fatalf("spot = %s, want %s", spot.Dec(), want.Dec())
	}
	cases := []struct {
		i, j   uint8
		dx, dy string
	}{
		{0, 1, "1000000000000000000", "993392763165960203"},
		{0, 1, "1000000000000000000000", "992466956446451433954"},
		{0, 1, "25000000000000000000000", "22115522608751586657972"},
		{1, 0, "1000000000000000000", "1006649480736478694"},
		{1, 0, "1000000000000000000000", "1005879820895319031423"},
		{1, 0, "25000000000000000000000", "24903979103180870668551"},
	}
	for _, c := range cases {
		dx := n(c.dx)
		got := GetDy(&preprodCurve, c.i, c.j, &dx)
		if want := n(c.dy); !got.Eq(&want) {
			t.Errorf("getDy(%d→%d, %s) = %s, want %s", c.i, c.j, c.dx, got.Dec(), c.dy)
		}
		// the exact-out search inverts it to the wei: its answer reaches dy, one wei less falls short
		dy := n(c.dy)
		dxAns, ok := TryGetDx(&preprodCurve, c.i, c.j, &dy, &zero)
		if !ok {
			t.Fatalf("tryGetDx(%s) refused", c.dy)
		}
		reach := GetDy(&preprodCurve, c.i, c.j, &dxAns)
		var less uint256.Int
		less.SubUint64(&dxAns, 1)
		short := GetDy(&preprodCurve, c.i, c.j, &less)
		if reach.Lt(&dy) || !short.Lt(&dy) {
			t.Errorf("tryGetDx(%s) = %s: reaches %s, one less gives %s", c.dy, dxAns.Dec(), reach.Dec(), short.Dec())
		}
	}
	// a floor above the answer is the answer; an output the reserve cannot supply is refused
	dy := n("1006649480736478694")
	floor := n("2000000000000000000")
	if got, ok := TryGetDx(&preprodCurve, 1, 0, &dy, &floor); !ok || !got.Eq(&floor) {
		t.Errorf("tryGetDx with floor = (%s, %v), want (%s, true)", got.Dec(), ok, floor.Dec())
	}
	if got, ok := TryGetDx(&preprodCurve, 1, 0, &preprodCurve.Reserve0, &zero); ok || !got.IsZero() {
		t.Errorf("tryGetDx(reserve0) = (%s, %v), want (0, false)", got.Dec(), ok)
	}
}

func TestTSVectorsTryGetD(t *testing.T) {
	vectors := []struct {
		ann, gamma, x0, x1, value string
		ok                        bool
	}{
		{"40000000", "20000000000000000", "1000000000000000000000000", "5000000000000000000000", "333540847732088340328553", true},
		{"400000000", "20000000000000000", "1000000000000000000000000", "5000000000000000000000", "553506675081625515571248", true},
		{"40000000", "50000000000000000", "1000000000000000000000000", "5000000000000000000000", "0", false},
		{"400000000", "50000000000000000", "1000000000000000000000000", "50000000000000000000000", "1018647432201934526130192", true},
		{"400000000", "200000000000000000", "1000000000000000000000000", "100000000000000000000000", "1098953162536134302535213", true},
		{"400000000", "200000000000000000", "1000000000000000000000000", "50000000000000000000000", "0", false},
		{"400000000", "200000000000000000", "60000000000000000", "30000000000000000", "89999319600989119", false},
		{"400000000", "200000000000000000", "1000000000000000", "300000000000000", "1299920427802509", false},
		{"213172075", "144467139459463024", "281472829236712", "79226349137", "0", false},
	}
	for _, v := range vectors {
		ann, gamma, x0, x1 := n(v.ann), n(v.gamma), n(v.x0), n(v.x1)
		d, ok := TryGetD(&ann, &gamma, &x0, &x1)
		if want := n(v.value); !d.Eq(&want) || ok != v.ok {
			t.Errorf("tryGetD(%s, %s, %s, %s) = (%s, %v), want (%s, %v)", v.ann, v.gamma, v.x0, v.x1, d.Dec(), ok, v.value, v.ok)
		}
	}
}

func TestTSVectorsLowScaleTryGetDx(t *testing.T) {
	type vec struct {
		st     State
		dy, dx string
	}
	st := func(ann, gamma, ps, d, p0, p1, r0, r1 string) State {
		return State{Ann: n(ann), Gamma: n(gamma), PriceScale: n(ps), D: n(d), Precision0: n(p0), Precision1: n(p1), Reserve0: n(r0), Reserve1: n(r1)}
	}
	vectors := []vec{
		{st("4000", "10000000000", "20000", "34641047834800890721523", "1000000000000", "1", "10000000000", "1500000000000000006424300000000000000"), "9990032", "1499999881379964753800000000000000"},
		{st("4000", "10000000000", "1000000", "34641047834800890721523", "1000000000000", "1", "10000000000", "30000000000000000128486000000000000"), "9990032", "29999997627599295076000000000000"},
		{st("4000000", "10000000000000000", "20000", "37173983299035921774692", "1", "1", "10000000000000000007919", "1500000000000000006424300000000000000"), "13024716905983", "1499999999625000000000000000"},
		{st("400000000", "200000000000000000", "20000", "39998313614376216634360", "1", "1", "10000000000000000007919", "1500000000000000006424300000000000000"), "29975117929261105560", "1500000000000000013850000000000000"},
		{st("400000000", "200000000000000000", "20000", "39998313614376216634360", "1", "1", "10000000000000000007919", "1500000000000000006424300000000000000"), "29975117929261105561", "1499999999999999985700000000000000"},
		{st("400000000", "200000000000000000", "1000000", "39998313614376216634360", "1", "1", "10000000000000000007919", "30000000000000000128486000000000000"), "29975290961559", "29999999997527000000000000"},
	}
	for i, v := range vectors {
		dy := n(v.dy)
		got, ok := TryGetDx(&v.st, 1, 0, &dy, &zero)
		if want := n(v.dx); !ok || !got.Eq(&want) {
			t.Errorf("vector %d: tryGetDx = (%s, %v), want (%s, true)", i, got.Dec(), ok, v.dx)
		}
	}
}
