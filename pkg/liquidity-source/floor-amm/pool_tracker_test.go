package flooramm

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/goccy/go-json"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"

	floorv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/floor-amm/math/v2"
)

// The tracker's decode: every golden book (before and after each walk) as FloorAmmViewsV2's launchBook and
// launchFeeCurve would return it, ABI-encoded with the forge ABI, decoded the way ethrpc does (UnpackIntoInterface into
// the first field), mapped by extraOf: the book must come back identical, its fee curve included, at the storage's band
// width (24) and at a 4-slot one.

func viewOf(b *floorv2.Book, slots int) launchBookV {
	bv := launchBookV{SqrtP: b.SqrtP.ToBig(), SqrtF: b.SqrtF.ToBig(), F: b.Floor.ToBig(), NRanges: b.NRanges,
		SqrtLMax: b.SqrtLMax.ToBig(), FloorTokens: b.FloorTokens, NBands: b.NBands, NC: b.NC, CkAtF: b.CkAtF.ToBig(),
		CkFloorTokens: b.CkFloorTokens, Graduated: b.Graduated, FeePpm: b.FeePpm,
		KAtF: b.KAtF.ToBig(), KFloorTokens: b.KFloorTokens, Kpot: b.Kpot,
		BandMoney: make([]*big.Int, slots), BandTokens: make([]uint64, slots), BandEdge: make([]*big.Int, slots+1),
		BandF: make([]*big.Int, slots), BandFClaim: make([]*big.Int, slots)}
	for i := 0; i < slots; i++ {
		bv.BandMoney[i], bv.BandTokens[i] = b.BandMoney[i].ToBig(), b.BandTokens[i]
		bv.BandF[i], bv.BandFClaim[i] = b.BandF[i].ToBig(), b.BandFClaim[i].ToBig()
	}
	for i := 0; i <= slots; i++ {
		bv.BandEdge[i] = b.BandEdge[i].ToBig()
	}
	for i := range bv.Ranges {
		r := &b.Ranges[i]
		bv.Ranges[i] = bookRangeV{SqrtA: r.SqrtA.ToBig(), SqrtB: r.SqrtB.ToBig(), Tokens: r.Tokens, AskLeft: r.AskLeft,
			Back: r.Back, Place: r.Place.ToBig(), ThetaBps: r.ThetaBps, PsiBps: r.PsiBps, Kind: r.Kind, Class: r.Class}
	}
	return bv
}

func curveOf(b *floorv2.Book) feeCurveV {
	return feeCurveV{FeeStartPpm: b.FeeStartPpm, SqrtFeeA: b.SqrtFeeA.ToBig(), SqrtFeeB: b.SqrtFeeB.ToBig()}
}

// overTheWire packs the views with the forge ABI and decodes them as ethrpc does.
func overTheWire(t *testing.T, bv launchBookV, cv feeCurveV) (launchBookV, feeCurveV) {
	t.Helper()
	raw, err := floorAmmViewsABI.Methods[methodLaunchBook].Outputs.Pack(bv)
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Book launchBookV }
	if err := floorAmmViewsABI.UnpackIntoInterface(&out, methodLaunchBook, raw); err != nil {
		t.Fatal(err)
	}
	rawCurve, err := floorAmmViewsABI.Methods[methodFeeCurve].Outputs.Pack(cv)
	if err != nil {
		t.Fatal(err)
	}
	var outCurve struct{ Curve feeCurveV }
	if err := floorAmmViewsABI.UnpackIntoInterface(&outCurve, methodFeeCurve, rawCurve); err != nil {
		t.Fatal(err)
	}
	return out.Book, outCurve.Curve
}

func fitsSlots(b *floorv2.Book, k int) bool {
	for i := k; i < floorv2.BidsMax; i++ {
		if !b.BandMoney[i].IsZero() || b.BandTokens[i] != 0 || !b.BandEdge[i+1].IsZero() || !b.BandF[i].IsZero() ||
			!b.BandFClaim[i].IsZero() {
			return false
		}
	}
	return true
}

func TestTrackerDecodesViews(t *testing.T) {
	n := map[string]int{}
	for _, c := range loadBookCases(t) {
		for _, raw := range []json.RawMessage{c.StateIn, c.StateOut} {
			if raw == nil {
				continue
			}
			b := bookOf(t, raw)
			slots := []int{floorv2.BidsMax}
			if fitsSlots(&b, 4) {
				slots = append(slots, 4)
			}
			for _, k := range slots {
				bv, cv := overTheWire(t, viewOf(&b, k), curveOf(&b))
				ex, err := extraOf(&bv, &cv)
				if err != nil {
					t.Fatalf("%s: %v", c.ID, err)
				}
				if ex.Book != b {
					t.Fatalf("%s (%d slots): the view decodes to another book", c.ID, k)
				}
				n[fmt.Sprintf("slots %d", k)]++
				if !b.SqrtFeeB.IsZero() {
					n["curve"]++
				}
			}
		}
	}
	if n["slots 4"] == 0 || n["slots 24"] == 0 || n["curve"] == 0 {
		t.Fatalf("not exercised: %v", n)
	}
	t.Logf("%v", n)
}

func TestTrackerRefusesViews(t *testing.T) {
	b := bookOf(t, loadBookCases(t)[0].StateIn)
	cv := curveOf(&b)
	if bv := viewOf(&b, floorv2.BidsMax); func() error { _, err := extraOf(&bv, &cv); return err }() != nil {
		t.Fatal("the good view is refused")
	}
	for name, mut := range map[string]func(*launchBookV){
		"money past u128": func(v *launchBookV) { v.F = new(big.Int).Lsh(big.NewInt(1), 128) },
		"bands past 24":   func(v *launchBookV) { v.BandMoney = append(v.BandMoney, big.NewInt(0)) },
		"ranges past 48":  func(v *launchBookV) { v.NRanges = 49 },
	} {
		bv := viewOf(&b, floorv2.BidsMax)
		mut(&bv)
		if _, err := extraOf(&bv, &cv); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// the tracker's Extra feeds the simulator unchanged
	bad := feeCurveV{SqrtFeeA: big.NewInt(0), SqrtFeeB: new(big.Int).Lsh(big.NewInt(1), 128)}
	if bv := viewOf(&b, floorv2.BidsMax); func() error { _, err := extraOf(&bv, &bad); return err }() == nil {
		t.Error("a curve knot past u128: accepted")
	}
	bv := viewOf(&b, floorv2.BidsMax)
	ex, _ := extraOf(&bv, &cv)
	raw, _ := json.Marshal(ex)
	var back Extra
	if err := json.Unmarshal(raw, &back); err != nil || back != ex {
		t.Fatalf("Extra round trip: %v", err)
	}
}

// A curve launch read through both views prices its golden sells exactly; read without launchFeeCurve (the curve's end
// rate alone, as before the view) the same sells price otherwise.
func TestTrackerPricesCurveLaunches(t *testing.T) {
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(12), nil)
	exact, differ := 0, 0
	for _, c := range loadBookCases(t) {
		if c.Fn != "sell" || c.StateIn == nil || mustU(t, c.Args["min_out"]).Sign() != 0 {
			continue
		}
		if _, refused := c.Out["err"]; refused || mustU(t, c.Out["out"]).IsZero() || !mustU(t, c.Out["unfilled"]).IsZero() {
			continue
		}
		b := bookOf(t, c.StateIn)
		if b.SqrtFeeB.IsZero() {
			continue
		}
		in := new(big.Int).Mul(mustU(t, c.Args["tokens"]).ToBig(), scale)
		price := func(cv feeCurveV) *big.Int {
			bv, cv := overTheWire(t, viewOf(&b, floorv2.BidsMax), cv)
			ex, err := extraOf(&bv, &cv)
			if err != nil {
				t.Fatalf("%s: %v", c.ID, err)
			}
			raw, _ := json.Marshal(ex.Book)
			res, err := poolOf(t, raw, 18).CalcAmountOut(pool.CalcAmountOutParams{
				TokenAmountIn: pool.TokenAmount{Token: "token", Amount: in}, TokenOut: "quote"})
			if err != nil {
				t.Fatalf("%s: %v", c.ID, err)
			}
			return res.TokenAmountOut.Amount
		}
		if got, want := price(curveOf(&b)), mustU(t, c.Out["out"]).ToBig(); got.Cmp(want) != 0 {
			t.Fatalf("%s: out %s, golden %s", c.ID, got, want)
		}
		exact++
		if price(feeCurveV{SqrtFeeA: big.NewInt(0), SqrtFeeB: big.NewInt(0)}).Cmp(mustU(t, c.Out["out"]).ToBig()) != 0 {
			differ++
		}
	}
	if exact == 0 || differ == 0 {
		t.Fatalf("not exercised: %d exact, %d differ at the end rate", exact, differ)
	}
	t.Logf("%d curve sells exact, %d of them priced otherwise at the end rate", exact, differ)
}

func TestQuoteVetted(t *testing.T) {
	listed := &quoteEntry{Listed: true}
	if !quoteVetted(listed, false) || quoteVetted(&quoteEntry{}, false) || quoteVetted(nil, false) || !quoteVetted(nil, true) {
		t.Fatal("quoteVetted")
	}
	keep, still := vetLaunches([]unlistedLaunch{{ID: 1}, {ID: 2, Quote: [20]byte{1}}},
		map[common.Address]*quoteEntry{{}: listed, {1}: {}}, false)
	if len(keep) != 1 || keep[0].ID != 1 || len(still) != 1 || still[0].ID != 2 {
		t.Fatalf("vetLaunches: %v %v", keep, still)
	}
}

// TestUnlistedLaunchListedLater: the lister reads the registry, not the create event's `listed` flag (a lister has no
// log access), so a launch created with an unlisted quote is held back (pass 1) and listed once QuoteWritten has
// listed its quote (pass 2); a launch whose quote was listed at create is listed at once.
func TestUnlistedLaunchListedLater(t *testing.T) {
	late, early := common.Address{2}, common.Address{3}
	launches := []unlistedLaunch{{ID: 1, Quote: late}, {ID: 2, Quote: early}}
	keep, still := vetLaunches(launches, map[common.Address]*quoteEntry{late: {}, early: {Listed: true}}, false)
	if len(keep) != 1 || keep[0].ID != 2 || len(still) != 1 || still[0].ID != 1 {
		t.Fatalf("pass 1: keep %v still %v", keep, still)
	}
	keep, still = vetLaunches(still, map[common.Address]*quoteEntry{late: {Listed: true}}, false)
	if len(keep) != 1 || keep[0].ID != 1 || len(still) != 0 {
		t.Fatalf("pass 2: keep %v still %v", keep, still)
	}
}
