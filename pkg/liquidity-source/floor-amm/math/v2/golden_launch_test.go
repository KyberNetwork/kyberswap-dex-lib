package floorv2

import (
	"encoding/json"
	"testing"

	"github.com/holiman/uint256"
)

// TestGoldenClimb replays testdata/climb.json (every buy up the climbs of the preset rows, counted by its counts trailer) receipt for receipt.
func TestGoldenClimb(t *testing.T) {
	counts := replayBook(t, "climb")
	tr := goldenTrailer(t, "climb")
	if counts["buy"] != tr.Counts["buy"] || len(counts) != 1 {
		t.Fatalf("climb: want %d buys (counts trailer), got %v", tr.Counts["buy"], counts)
	}
}

type lbBounds map[string]string

func (b lbBounds) u(t *testing.T, k string) U {
	t.Helper()
	s, ok := b[k]
	if !ok {
		return U{}
	}
	return *uint256.MustFromDecimal(s)
}

// TestGoldenLaunchBook bounds-checks testdata/launch_book.json (the engine's launch book, 1,020 trades): the fees are
// exact on the book amount, the trader never beats the engine, and the outputs sit within the printed [min, max].
func TestGoldenLaunchBook(t *testing.T) {
	buys, sells, refused := 0, 0, 0
	for _, c := range loadGolden(t, "launch_book") {
		var o lbBounds
		if err := json.Unmarshal(c.Out, &o); err != nil {
			t.Fatal(err)
		}
		bk := bookFromJSON(t, c.StateIn)
		// the engine book charges its five legs at fee_ppm in Bonding too (A-12 own fees), not the presets' two
		bk.OwnFees = true
		switch c.Fn {
		case "buy":
			buys++
			g := gU(t, c.Args["gross"])
			r, err := Buy(&bk, g, 0)
			if err != nil {
				refused++
				if !isZ(o.u(t, "tokens_out_min")) || (err != ErrNothingToDo && err != ErrBookEmpty) {
					t.Errorf("%s: buy %s refused %v with tokens_out_min %s", c.ID, g.Dec(), err, o["tokens_out_min"])
				}
				continue
			}
			if FeeLegsOf(r.Net, &bk.FeePpm) != r.Fees {
				t.Errorf("%s: fees are not exact on the book amount", c.ID)
			}
			if r.Tokens > g64u(o.u(t, "tokens_out_max")) || r.Tokens < g64u(o.u(t, "tokens_out_min")) {
				t.Errorf("%s: tokens %d outside [%s, %s]", c.ID, r.Tokens, o["tokens_out_min"], o["tokens_out_max"])
			}
			if gt(r.Net, o.u(t, "book_in_max")) || lt(r.Net, o.u(t, "book_in_min")) {
				t.Errorf("%s: net %s outside [%s, %s]", c.ID, r.Net.Dec(), o["book_in_min"], o["book_in_max"])
			}
			if m := o.u(t, "p_after_max"); gt(r.SqrtAfter, add(m, slackOf(m))) {
				t.Errorf("%s: sqrt_after %s above the engine's %s (+1e-7 rounding slack)", c.ID, r.SqrtAfter.Dec(), o["p_after_max"])
			}
		case "sell":
			sells++
			x := g64(t, c.Args["tokens"])
			r, err := Sell(&bk, x, U{})
			if err != nil {
				refused++
				small := o.u(t, "book_out_min")
				if (err != ErrNothingToDo && err != ErrBookEmpty) || gt(small, o.u(t, "book_out_max")) {
					t.Errorf("%s: sell %d refused %v", c.ID, x, err)
				}
				continue
			}
			if FeeLegsOf(r.Gross, &bk.FeePpm) != r.Fees {
				t.Errorf("%s: fees are not exact on the gross", c.ID)
			}
			filled := r.TokensIn - r.Unfilled
			if gt(r.Gross, o.u(t, "book_out_max")) || lt(r.Gross, o.u(t, "book_out_min")) {
				t.Errorf("%s: gross %s outside [%s, %s]", c.ID, r.Gross.Dec(), o["book_out_min"], o["book_out_max"])
			}
			if filled > g64u(o.u(t, "tokens_in_max")) || filled < g64u(o.u(t, "tokens_in_min")) {
				t.Errorf("%s: filled %d outside [%s, %s]", c.ID, filled, o["tokens_in_min"], o["tokens_in_max"])
			}
			if p := o.u(t, "p_after_min"); lt(r.SqrtAfter, p) {
				t.Errorf("%s: sqrt_after %s below the engine's %s", c.ID, r.SqrtAfter.Dec(), p.Dec())
			}
		default:
			t.Fatalf("%s: unknown fn %q", c.ID, c.Fn)
		}
	}
	if buys+sells != 1020 {
		t.Fatalf("launch_book: want 1,020 trades, got %d buys + %d sells", buys, sells)
	}
	t.Logf("%d buys, %d sells, %d refused", buys, sells, refused)
}

func g64u(v U) uint64 { return v.Uint64() }

// slackOf is the engine bound's rounding slack on a price: the printed p_after is the ideal at the amount actually traded;
// the engine check (research/v2-model/check.py) widens it by the walk's money slack, which a tenth of a millionth covers
// on every printed case (the measured worst is 1.6e-8).
func slackOf(m U) U { var z U; z.Div(&m, uint256.NewInt(10_000_000)); return z }
