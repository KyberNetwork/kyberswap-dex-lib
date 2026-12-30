package floorv2

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"testing"

	"github.com/holiman/uint256"
)

// golden/v2 (book, fees, supply) and the A-32 walk-cap family (walkcap) replayed bit for bit: every case's outputs and, for buy / sell, the trader's receipt and
// the parts of the book after that the walk alone decides (the program's split and re-lay of C + K are not ported: no
// quote reads them).
// testdata/v2 is copied from floor-math by adapters' fixtures_v2.py, walkcap.json printed by walkcap_gen from floor-math's
// own buy_steps_with; never edited by hand.

type gCase struct {
	ID       string                     `json:"id"`
	Fn       string                     `json:"fn"`
	StateIn  map[string]json.RawMessage `json:"state_in"`
	Args     map[string]json.RawMessage `json:"args"`
	Out      json.RawMessage            `json:"out"`
	StateOut json.RawMessage            `json:"state_out"`
}

func loadGolden(t *testing.T, section string) []gCase {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + section + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Schema  string  `json:"schema"`
		Version int     `json:"version"`
		Cases   []gCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if f.Schema != "floor-math/v2/"+section || f.Version != 1 || len(f.Cases) == 0 {
		t.Fatalf("%s: schema %q v%d, %d cases", section, f.Schema, f.Version, len(f.Cases))
	}
	return f.Cases
}

// goldenTrailer reads the generator's counts trailer (cases per fn, written by golden/v2's gen.rs) of a section's
// file; the replay's own tally is held to it, never to a number pinned here.
type goldenTrailerData struct {
	Counts map[string]int
}

func goldenTrailer(t *testing.T, section string) goldenTrailerData {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + section + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Counts map[string]string `json:"counts"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Counts) == 0 {
		t.Fatalf("%s: no counts trailer", section)
	}
	tr := goldenTrailerData{Counts: map[string]int{}}
	for fn, v := range f.Counts {
		n, err := strconv.Atoi(v)
		if err != nil {
			t.Fatalf("%s: counts[%q] = %q: %v", section, fn, v, err)
		}
		tr.Counts[fn] = n
	}
	return tr
}

func str(t *testing.T, m json.RawMessage) string {
	var s string
	if err := json.Unmarshal(m, &s); err != nil {
		t.Fatalf("not a string: %s", m)
	}
	return s
}

func gU(t *testing.T, m json.RawMessage) U { return *uint256.MustFromDecimal(str(t, m)) }
func g64(t *testing.T, m json.RawMessage) uint64 {
	v, err := strconv.ParseUint(str(t, m), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func gInt(t *testing.T, m json.RawMessage) uint64 {
	var v uint64
	if err := json.Unmarshal(m, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func gStrs(t *testing.T, m json.RawMessage) []json.RawMessage {
	var a []json.RawMessage
	if err := json.Unmarshal(m, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

func bookFromJSON(t *testing.T, s map[string]json.RawMessage) Book {
	var b Book
	b.SqrtP, b.SqrtF, b.SqrtLMax = gU(t, s["sqrt_p"]), gU(t, s["sqrt_f"]), gU(t, s["sqrt_l_max"])
	b.Floor, b.FloorTokens = gU(t, s["floor"]), g64(t, s["floor_tokens"])
	b.NBands, b.NC = uint8(gInt(t, s["n_bands"])), uint8(gInt(t, s["n_c"]))
	for i, v := range gStrs(t, s["band_edge"]) {
		b.BandEdge[i] = gU(t, v)
	}
	for i, v := range gStrs(t, s["band_money"]) {
		b.BandMoney[i] = gU(t, v)
	}
	for i, v := range gStrs(t, s["band_tokens"]) {
		b.BandTokens[i] = g64(t, v)
	}
	for i, v := range gStrs(t, s["band_f"]) {
		b.BandF[i] = gU(t, v)
	}
	for i, v := range gStrs(t, s["band_f_claim"]) {
		b.BandFClaim[i] = gU(t, v)
	}
	b.CkAtF, b.CkFloorTokens = gU(t, s["ck_at_f"]), g64(t, s["ck_floor_tokens"])
	// K own pot: a state printed before the two pots has none of these (one pot, kpot false)
	if raw, ok := s["kpot"]; ok {
		b.Kpot = string(raw) == "true"
		b.KAtF, b.KFloorTokens = gU(t, s["k_at_f"]), g64(t, s["k_floor_tokens"])
	}
	for i, v := range gStrs(t, s["fee_ppm"]) {
		b.FeePpm[i] = uint32(g64(t, v))
	}
	if raw, ok := s["fee_start_ppm"]; ok {
		for i, v := range gStrs(t, raw) {
			b.FeeStartPpm[i] = uint32(g64(t, v))
		}
		b.SqrtFeeA, b.SqrtFeeB = gU(t, s["sqrt_fee_a"]), gU(t, s["sqrt_fee_b"])
	}
	if err := json.Unmarshal(s["graduated"], &b.Graduated); err != nil {
		t.Fatal(err)
	}
	b.NRanges = uint8(gInt(t, s["n_ranges"]))
	var rs []map[string]json.RawMessage
	if err := json.Unmarshal(s["ranges"], &rs); err != nil {
		t.Fatal(err)
	}
	for i, r := range rs {
		b.Ranges[i] = Range{SqrtA: gU(t, r["sqrt_a"]), SqrtB: gU(t, r["sqrt_b"]), Tokens: g64(t, r["tokens"]),
			AskLeft: g64(t, r["ask_left"]), Back: g64(t, r["back"]), Place: gU(t, r["place"]),
			ThetaBps: uint16(gInt(t, r["theta_bps"])),
			PsiBps:   uint16(gInt(t, r["psi_bps"])), Kind: uint8(gInt(t, r["kind"])), Class: uint8(gInt(t, r["class"]))}
	}
	return b
}

func d64(v uint64) string { return strconv.FormatUint(v, 10) }
func dU(v U) string       { return v.Dec() }

func arr64[T uint64 | uint32](a []T) []string {
	s := make([]string, len(a))
	for i, v := range a {
		s[i] = d64(uint64(v))
	}
	return s
}

func arrU(a []U) []string {
	s := make([]string, len(a))
	for i, v := range a {
		s[i] = dU(v)
	}
	return s
}

func bookMap(b *Book) map[string]any {
	edges := make([]string, len(b.BandEdge))
	for i, v := range b.BandEdge {
		edges[i] = dU(v)
	}
	rs := make([]map[string]any, b.NRanges)
	for i := range rs {
		r := b.Ranges[i]
		rs[i] = map[string]any{"sqrt_a": dU(r.SqrtA), "sqrt_b": dU(r.SqrtB), "tokens": d64(r.Tokens),
			"ask_left": d64(r.AskLeft), "back": d64(r.Back), "place": dU(r.Place),
			"theta_bps": r.ThetaBps, "psi_bps": r.PsiBps, "kind": r.Kind, "class": r.Class}
	}
	m := map[string]any{"sqrt_p": dU(b.SqrtP), "sqrt_f": dU(b.SqrtF), "sqrt_l_max": dU(b.SqrtLMax),
		"floor": dU(b.Floor), "floor_tokens": d64(b.FloorTokens),
		"n_bands": b.NBands, "n_c": b.NC, "band_edge": edges, "band_money": arrU(b.BandMoney[:]), "band_tokens": arr64(b.BandTokens[:]),
		"band_f": arrU(b.BandF[:]), "band_f_claim": arrU(b.BandFClaim[:]), "ck_at_f": dU(b.CkAtF),
		"ck_floor_tokens": d64(b.CkFloorTokens), "k_floor_tokens": d64(b.KFloorTokens), "fee_ppm": arr64(b.FeePpm[:]), "graduated": b.Graduated,
		"n_ranges": b.NRanges, "ranges": rs}
	if b.FeeStartPpm != [FeeLegs]uint32{} || !isZ(b.SqrtFeeA) || !isZ(b.SqrtFeeB) {
		m["fee_start_ppm"], m["sqrt_fee_a"], m["sqrt_fee_b"] = arr64(b.FeeStartPpm[:]), dU(b.SqrtFeeA), dU(b.SqrtFeeB)
	}
	return m
}

func errMap(err error) map[string]any { return map[string]any{"err": err.Error()} }

// same compares a Go value with the golden's JSON after one round trip through encoding/json.
func same(t *testing.T, id, what string, got any, want json.RawMessage) {
	t.Helper()
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var g, w any
	_ = json.Unmarshal(raw, &g)
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("%s %s:\n got  %s\n want %s", id, what, raw, want)
	}
}

// walkKeys are the book fields the walk alone decides: the split and the re-lay (not ported) move none of them.
var walkKeys = []string{"sqrt_p", "sqrt_l_max", "floor_tokens", "ck_floor_tokens", "k_floor_tokens", "graduated", "n_ranges", "ranges"}

// programKeys are a receipt's parts the program computes after the walk (the split of a buy, the re-lay of a trade).
var programKeys = map[string]bool{"split": true, "relay": true}

// sameOut compares a receipt with the golden one on every field the walk and the fee legs decide.
func sameOut(t *testing.T, id string, got map[string]any, want json.RawMessage) {
	t.Helper()
	var w map[string]json.RawMessage
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatal(err)
	}
	for k := range w {
		if _, ok := got[k]; !ok && !programKeys[k] {
			t.Errorf("%s: golden receipt field %q is not checked", id, k)
		}
	}
	for k, v := range got {
		raw, ok := w[k]
		if !ok {
			t.Errorf("%s: receipt field %q is not in the golden one", id, k)
			continue
		}
		same(t, id, "out."+k, v, raw)
	}
}

// sameWalk compares the walk-decided fields of the book after with the golden book after.
func sameWalk(t *testing.T, c gCase, bk *Book) {
	t.Helper()
	var want map[string]json.RawMessage
	if err := json.Unmarshal(c.StateOut, &want); err != nil {
		t.Fatal(err)
	}
	got := bookMap(bk)
	for _, k := range walkKeys {
		w := want[k]
		if k == "ranges" {
			// the per-range Milestone cap is the split's, not the walk's, and no view returns it
			var rs []map[string]json.RawMessage
			if err := json.Unmarshal(w, &rs); err != nil {
				t.Fatal(err)
			}
			for _, r := range rs {
				delete(r, "ms_cap_ppm")
			}
			w, _ = json.Marshal(rs)
		}
		same(t, c.ID, "state_out."+k, got[k], w)
	}
}

func feePpm(t *testing.T, m json.RawMessage) [FeeLegs]uint32 {
	var p [FeeLegs]uint32
	for i, v := range gStrs(t, m) {
		p[i] = uint32(g64(t, v))
	}
	return p
}

// oracle/fees.json: the fee legs on an amount and a buy's book money from its gross.
func TestGoldenFees(t *testing.T) {
	counts := map[string]int{}
	for _, c := range loadGolden(t, "fees") {
		counts[c.Fn]++
		p := feePpm(t, c.Args["fee_ppm"])
		switch c.Fn {
		case "fee_legs":
			legs := FeeLegsOf(gU(t, c.Args["amount"]), &p)
			same(t, c.ID, "out", map[string]any{"fees": arrU(legs[:])}, c.Out)
		case "book_from_gross":
			net := NetFromGross(gU(t, c.Args["gross"]), &p)
			legs := FeeLegsOf(net, &p)
			same(t, c.ID, "out", map[string]any{"net": dU(net), "fees": arrU(legs[:])}, c.Out)
		default:
			t.Fatalf("%s: unknown fn %q", c.ID, c.Fn)
		}
	}
	t.Log(fmt.Sprint(counts))
}

// oracle/supply.json: circulating and s_below. The dead-address families are the tracker's reads, not the math's.
func TestGoldenSupply(t *testing.T) {
	counts := map[string]int{}
	for _, c := range loadGolden(t, "supply") {
		counts[c.Fn]++
		switch c.Fn {
		case "circulating":
			s, err := Circulating(g64(t, c.Args["minted"]), g64(t, c.Args["burned"]), g64(t, c.Args["for_sale"]),
				g64(t, c.Args["bought_back"]), g64(t, c.Args["dead"]))
			if err != nil {
				same(t, c.ID, "out", errMap(err), c.Out)
			} else {
				same(t, c.ID, "out", map[string]any{"s": d64(s)}, c.Out)
			}
		case "s_below":
			v := SBelow(g64(t, c.Args["s"]), g64(t, c.Args["x_c"]), g64(t, c.Args["x_k"]))
			same(t, c.ID, "out", map[string]any{"s_below": d64(v)}, c.Out)
		case "is_evm_dead", "is_solana_dead_holder":
		default:
			t.Fatalf("%s: unknown fn %q", c.ID, c.Fn)
		}
	}
	t.Log(fmt.Sprint(counts))
}

// oracle/sqrt.json: the range math, one rounding each (line_sqrt is sqrt_scale_down_bps, as floor-math replays it).
func TestGoldenSqrt(t *testing.T) {
	counts := map[string]int{}
	for _, c := range loadGolden(t, "sqrt") {
		counts[c.Fn]++
		a := func(k string) U { return gU(t, c.Args[k]) }
		r := Down
		if raw, ok := c.Args["round"]; ok && str(t, raw) == "up" {
			r = Up
		}
		var v U
		var err error
		switch c.Fn {
		case "money_between":
			v, err = MoneyBetween(a("l"), a("a"), a("b"), r)
		case "tokens_between":
			v, err = TokensBetween(a("l"), a("a"), a("b"), r)
		case "sqrt_after_money":
			v, err = SqrtAfterMoney(a("l"), a("p"), a("money"))
		case "sqrt_after_tokens":
			v, err = SqrtAfterTokens(a("l"), a("p"), a("tokens"))
		case "liquidity_for_tokens":
			v, err = LiquidityForTokens(a("a"), a("b"), a("tokens"))
		case "liquidity_for_money":
			v, err = LiquidityForMoney(a("a"), a("b"), a("money"))
		case "flat_tokens_for_money":
			v, err = FlatTokensForMoney(a("s"), a("money"), r)
		case "flat_money_for_tokens":
			v, err = FlatMoneyForTokens(a("s"), a("tokens"), r)
		case "sqrt_of_ratio":
			v, err = SqrtOfRatio(a("money"), a("tokens"))
		case "line_sqrt":
			v, err = SqrtScaleDownBps(a("low"), uint16(g64(t, c.Args["w_bps"])))
		default:
			t.Fatalf("%s: unknown fn %q", c.ID, c.Fn)
		}
		// the oracle prints the exact value; one past u128 is the Rust's None (as floor-math's own replay reads it)
		var o map[string]json.RawMessage
		_ = json.Unmarshal(c.Out, &o)
		want, overflow := uint256.FromDecimal(str(t, o["value"]))
		if overflow != nil || !fits128(*want) {
			if err == nil {
				t.Errorf("%s %s: got %s, want out of u128", c.ID, c.Fn, v.Dec())
			}
			continue
		}
		if err != nil || !eq(v, *want) {
			t.Errorf("%s %s: got %s (%v), want %s", c.ID, c.Fn, v.Dec(), err, want.Dec())
		}
	}
	t.Log(fmt.Sprint(counts))
}

func TestGoldenBook(t *testing.T) {
	counts := replayBook(t, "book")
	if counts["buy"] == 0 || counts["sell"] == 0 {
		t.Fatalf("golden sections missing: %v", counts)
	}
	t.Log(fmt.Sprint(counts))
}

// TestGoldenWalkCap replays the A-32 walk-cap family (testdata/walkcap.json, printed by floor-math's own
// trade::buy_steps_with): buys bounded below MaxWalkSteps, Solana's SolBuyWalkSteps among them, receipt for receipt.
func TestGoldenWalkCap(t *testing.T) {
	capped := 0
	for _, c := range loadGolden(t, "walkcap") {
		if c.Fn != "buy" || c.Args["walk_steps"] == nil {
			t.Fatalf("%s: a walk-cap case is a bounded buy", c.ID)
		}
		var o struct {
			Steps     uint8 `json:"steps"`
			BudgetHit bool  `json:"budget_hit"`
		}
		_ = json.Unmarshal(c.Out, &o)
		if o.BudgetHit && o.Steps < MaxWalkSteps && uint64(o.Steps) == gInt(t, c.Args["walk_steps"]) {
			capped++
		}
	}
	if capped == 0 {
		t.Fatal("walkcap: no case stops at a bound below MaxWalkSteps")
	}
	counts := replayBook(t, "walkcap")
	t.Log(fmt.Sprint(counts), " capped below MaxWalkSteps: ", capped)
}

// replayBook replays one book-shaped section: buys (bounded by args.walk_steps when present) and sells.
func replayBook(t *testing.T, section string) map[string]int {
	counts := map[string]int{}
	for _, c := range loadGolden(t, section) {
		counts[c.Fn]++
		switch c.Fn {
		case "buy":
			bk := bookFromJSON(t, c.StateIn)
			before := bk
			steps := uint8(MaxWalkSteps)
			if raw, ok := c.Args["walk_steps"]; ok {
				steps = uint8(gInt(t, raw))
			}
			r, err := BuySteps(&bk, gU(t, c.Args["gross"]), g64(t, c.Args["min_tokens"]), steps)
			if err != nil {
				same(t, c.ID, "out", errMap(err), c.Out)
				if bk != before {
					t.Errorf("%s: a refused buy moved the book", c.ID)
				}
			} else {
				sameOut(t, c.ID, map[string]any{"gross": dU(r.Gross), "net": dU(r.Net), "refund": dU(r.Refund),
					"tokens": d64(r.Tokens), "fees": arrU(r.Fees[:]), "from_resale": d64(r.FromResale),
					"from_first": d64(r.FromFirst), "steps": r.Steps, "budget_hit": r.BudgetHit,
					"graduated_now": r.GraduatedNow, "sqrt_before": dU(r.SqrtBefore), "sqrt_after": dU(r.SqrtAfter)}, c.Out)
				sameWalk(t, c, &bk)
			}
		case "sell":
			bk := bookFromJSON(t, c.StateIn)
			before := bk
			r, err := Sell(&bk, g64(t, c.Args["tokens"]), gU(t, c.Args["min_out"]))
			if err != nil {
				same(t, c.ID, "out", errMap(err), c.Out)
				if bk != before {
					t.Errorf("%s: a refused sell moved the book", c.ID)
				}
			} else {
				sameOut(t, c.ID, map[string]any{"tokens_in": d64(r.TokensIn), "unfilled": d64(r.Unfilled),
					"gross": dU(r.Gross), "fees": arrU(r.Fees[:]), "out": dU(r.Out), "steps": r.Steps,
					"sqrt_before": dU(r.SqrtBefore), "sqrt_after": dU(r.SqrtAfter), "from_f": dU(r.FromF),
					"from_k": dU(r.FromK), "from_c": dU(r.FromC)}, c.Out)
				sameWalk(t, c, &bk)
			}
		default:
			t.Fatalf("%s: unknown fn %q", c.ID, c.Fn)
		}
	}
	return counts
}
