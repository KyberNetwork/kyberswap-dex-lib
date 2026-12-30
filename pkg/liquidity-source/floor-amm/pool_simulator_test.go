package flooramm

import (
	"math/big"
	"os"
	"testing"

	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	floorv2 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/floor-amm/math/v2"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/valueobject"
)

// The simulator replays math/v2/testdata/book.json (the protocol's own book walks, copied verbatim from its goldens):
// every buy and sell through CalcAmountOut, the receipt against the golden one, then UpdateBalance against the golden
// book after on the fields the walk decides (the split and the re-lay are the program's, not quoted); a refused trade is
// an error and moves nothing.

type bookCase struct {
	ID       string          `json:"id"`
	Fn       string          `json:"fn"`
	StateIn  json.RawMessage `json:"state_in"`
	Args     map[string]any  `json:"args"`
	Out      map[string]any  `json:"out"`
	StateOut json.RawMessage `json:"state_out"`
}

func loadBookCases(t *testing.T) []bookCase {
	t.Helper()
	raw, err := os.ReadFile("math/v2/testdata/book.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Cases []bookCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f.Cases
}

func mustU(t *testing.T, v any) *uint256.Int {
	t.Helper()
	s, _ := v.(string)
	z, err := uint256.FromDecimal(s)
	if err != nil {
		t.Fatalf("u256 %v", v)
	}
	return z
}

// poolOf is the entity a tracker would write for a book, with a token of dec decimals.
func poolOf(t *testing.T, book json.RawMessage, dec uint8) *PoolSimulator {
	return poolOn(t, book, dec, false, valueobject.ChainIDEthereum)
}

func poolOn(t *testing.T, book json.RawMessage, dec uint8, native bool, chain valueobject.ChainID) *PoolSimulator {
	t.Helper()
	extra, _ := json.Marshal(map[string]json.RawMessage{"book": book})
	static, _ := json.Marshal(StaticExtra{FloorAmm: "0xf100", LaunchID: 7, IsNative: native})
	s, err := NewPoolSimulator(entity.Pool{Address: "0xf100-7", Exchange: DexType, Type: DexType,
		Tokens:   []*entity.PoolToken{{Address: "quote", Decimals: 6}, {Address: "token", Decimals: dec}},
		Reserves: entity.PoolReserves{"0", "0"}, Extra: string(extra), StaticExtra: string(static)}, chain)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func bookOf(t *testing.T, raw json.RawMessage) floorv2.Book {
	t.Helper()
	var b floorv2.Book
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSimulatorReplaysGoldenBook(t *testing.T) {
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(12), nil)
	n := map[string]int{}
	for _, c := range loadBookCases(t) {
		if (c.Fn != "buy" && c.Fn != "sell") || c.StateIn == nil {
			continue
		}
		s := poolOf(t, c.StateIn, 18)
		before := s.book
		_, refusedCase := c.Out["err"]
		var p pool.CalcAmountOutParams
		if c.Fn == "buy" {
			if mustU(t, c.Args["min_tokens"]).Sign() != 0 {
				continue
			}
			p = pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "quote", Amount: mustU(t, c.Args["gross"]).ToBig()}, TokenOut: "token"}
		} else {
			if mustU(t, c.Args["min_out"]).Sign() != 0 {
				continue
			}
			in := new(big.Int).Mul(mustU(t, c.Args["tokens"]).ToBig(), scale)
			p = pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "token", Amount: in}, TokenOut: "quote"}
		}
		res, err := s.CalcAmountOut(p)
		if s.book != before {
			t.Fatalf("%s: the quote moved the simulator's book", c.ID)
		}
		if refusedCase || (c.Fn == "buy" && mustU(t, c.Out["tokens"]).IsZero()) || (c.Fn == "sell" && mustU(t, c.Out["out"]).IsZero()) {
			if err == nil {
				t.Fatalf("%s: priced a trade the book refuses", c.ID)
			}
			n["refused"]++
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		isBuy := c.Fn == "buy"
		meta, ok := s.GetMetaInfo(p.TokenAmountIn.Token, p.TokenOut).(MetaInfo)
		if !ok || meta.IsBuy != isBuy || meta.FloorAmm != "0xf100" || meta.LaunchID != 7 {
			t.Fatalf("%s: unexpected metadata: %+v", c.ID, meta)
		}
		si, ok := res.SwapInfo.(*SwapInfo)
		if !ok || si.IsBuy != isBuy || si.FloorAmm != "0xf100" || si.LaunchID != 7 {
			t.Fatalf("%s: unexpected swap info: %+v", c.ID, res.SwapInfo)
		}
		var want, back *big.Int
		if c.Fn == "buy" {
			want = new(big.Int).Mul(mustU(t, c.Out["tokens"]).ToBig(), scale)
			back = mustU(t, c.Out["refund"]).ToBig()
		} else {
			want = mustU(t, c.Out["out"]).ToBig()
			back = new(big.Int).Mul(mustU(t, c.Out["unfilled"]).ToBig(), scale)
		}
		if res.TokenAmountOut.Amount.Cmp(want) != 0 {
			t.Fatalf("%s: out %s, golden %s", c.ID, res.TokenAmountOut.Amount, want)
		}
		got := big.NewInt(0)
		if res.RemainingTokenAmountIn != nil {
			got = res.RemainingTokenAmountIn.Amount
		}
		if got.Cmp(back) != 0 {
			t.Fatalf("%s: remaining %s, golden %s", c.ID, got, back)
		}
		s.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: res.SwapInfo})
		if c.StateOut != nil {
			got, want := s.book, bookOf(t, c.StateOut)
			if got.SqrtP != want.SqrtP || got.SqrtLMax != want.SqrtLMax || got.FloorTokens != want.FloorTokens ||
				got.CkFloorTokens != want.CkFloorTokens || got.Graduated != want.Graduated || got.Ranges != want.Ranges {
				t.Fatalf("%s: the walk's book after is not the golden one", c.ID)
			}
			if err := got.CheckWalked(); err != nil {
				t.Fatalf("%s: the book after: %v", c.ID, err)
			}
		}
		n[c.Fn]++
	}
	if n["buy"] < 10 || n["sell"] < 5 {
		t.Fatalf("not exercised: %v", n)
	}
	t.Logf("%v", n)
}

func TestSimulatorRefusesShape(t *testing.T) {
	c := loadBookCases(t)[0]
	for _, tc := range []struct {
		name string
		dec  uint8
		ex   string
	}{{"decimals under 6", 5, `{"book":` + string(c.StateIn) + `}`}, {"not a book", 18, `{"book":{"sqrt_p":1}}`}} {
		_, err := NewPoolSimulator(entity.Pool{Tokens: []*entity.PoolToken{{Address: "q"}, {Address: "t", Decimals: tc.dec}},
			Extra: tc.ex, StaticExtra: "{}"}, valueobject.ChainIDEthereum)
		if err == nil {
			t.Errorf("%s: accepted", tc.name)
		}
	}
	s := poolOf(t, c.StateIn, 18)
	if _, err := s.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "token",
		Amount: big.NewInt(999_999_999_999)}, TokenOut: "quote"}); err != ErrSubUnit {
		t.Errorf("a sell under one math unit: %v", err)
	}
	if _, err := s.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "quote",
		Amount: new(big.Int).Lsh(big.NewInt(1), 128)}, TokenOut: "token"}); err != ErrOverflow {
		t.Errorf("a buy past u128: %v", err)
	}
	if _, err := s.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "quote",
		Amount: big.NewInt(1)}, TokenOut: "quote"}); err != ErrInvalidToken {
		t.Errorf("quote to quote: %v", err)
	}
}

func TestSimulatorStaleAfterSwap(t *testing.T) {
	var c bookCase
	for _, k := range loadBookCases(t) {
		if k.Fn == "buy" && k.StateIn != nil && mustU(t, k.Args["min_tokens"]).Sign() == 0 {
			if _, refused := k.Out["err"]; !refused && !mustU(t, k.Out["tokens"]).IsZero() {
				c = k
				break
			}
		}
	}
	if c.StateIn == nil {
		t.Fatal("no buy case")
	}
	p := pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "quote", Amount: mustU(t, c.Args["gross"]).ToBig()}, TokenOut: "token"}
	s := poolOf(t, c.StateIn, 18)
	res, err := s.CalcAmountOut(p)
	if err != nil {
		t.Fatal(err)
	}
	// a quote alone changes nothing: it can be asked again
	if _, err := s.CalcAmountOut(p); err != nil {
		t.Fatalf("second quote before any swap: %v", err)
	}
	s.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: res.SwapInfo})
	if _, err := s.CalcAmountOut(p); err != ErrStaleAfterSwap {
		t.Fatalf("quote after UpdateBalance: %v", err)
	}
	// a clone of the stale simulator is stale too
	if _, err := s.CloneState().(*PoolSimulator).CalcAmountOut(p); err != ErrStaleAfterSwap {
		t.Fatalf("quote on a clone of a stale simulator: %v", err)
	}
	// the tracker's refresh is a new simulator from the chain state
	if _, err := poolOf(t, c.StateIn, 18).CalcAmountOut(p); err != nil {
		t.Fatalf("fresh simulator: %v", err)
	}
}

// TestSimulatorArcNative: on Arc a native launch's money is the native coin's 18-decimal base units while the pool's
// quote token is the wrapped-native entry (the 6-decimal USDC interface on the same balance): amounts in are scaled up
// before the walk; money out, fees, the refund and the quote reserve down (rounded down). Elsewhere, and for an ERC-20
// quote on Arc, nothing is scaled.
func TestSimulatorArcNative(t *testing.T) {
	var c bookCase
	for _, k := range loadBookCases(t) {
		if k.Fn == "buy" && k.StateIn != nil && mustU(t, k.Args["min_tokens"]).Sign() == 0 {
			if _, refused := k.Out["err"]; !refused && !mustU(t, k.Out["tokens"]).IsZero() {
				c = k
				break
			}
		}
	}
	if c.StateIn == nil {
		t.Fatal("no buy case")
	}
	gross := mustU(t, c.Args["gross"]) // native base units
	scale := big.NewInt(1e12)
	in6 := new(big.Int).Quo(gross.ToBig(), scale)
	in6.Add(in6, big.NewInt(1)) // a whole 6-decimal amount past the golden gross
	arc := poolOn(t, c.StateIn, 18, true, valueobject.ChainIDArc)
	got, err := arc.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "quote", Amount: in6}, TokenOut: "token"})
	if err != nil {
		t.Fatal(err)
	}
	bk := bookOf(t, c.StateIn)
	g, _ := uint256.FromBig(new(big.Int).Mul(in6, scale))
	want, err := floorv2.Buy(&bk, *g, 0)
	if err != nil {
		t.Fatal(err)
	}
	var tok uint256.Int
	tok.Mul(uint256.NewInt(want.Tokens), uint256.NewInt(1e12))
	if got.TokenAmountOut.Amount.Cmp(tok.ToBig()) != 0 {
		t.Errorf("Arc native buy: %v tokens, want %v", got.TokenAmountOut.Amount, tok.ToBig())
	}
	if f := new(big.Int).Quo(feeSum(&want.Fees).ToBig(), scale); got.Fee.Amount.Cmp(f) != 0 {
		t.Errorf("Arc native fee: %v, want %v", got.Fee.Amount, f)
	}
	// the same pool off Arc, or with an ERC-20 quote on Arc, reads the amount as base units
	for _, p := range []*PoolSimulator{poolOn(t, c.StateIn, 18, true, valueobject.ChainIDBase), poolOn(t, c.StateIn, 18, false, valueobject.ChainIDArc)} {
		r, err := p.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "quote", Amount: gross.ToBig()}, TokenOut: "token"})
		if err != nil {
			t.Fatal(err)
		}
		b := bookOf(t, c.StateIn)
		if exp, _ := floorv2.QuoteBuy(&b, *gross); r.TokenAmountOut.Amount.Cmp(new(big.Int).Mul(new(big.Int).SetUint64(exp.Tokens), scale)) != 0 {
			t.Errorf("unscaled pool: %v tokens", r.TokenAmountOut.Amount)
		}
	}
	// the sell's money out comes back at 6 decimals (both refuse alike on a book with no bid)
	sold, errA := arc.CalcAmountOut(pool.CalcAmountOutParams{TokenAmountIn: pool.TokenAmount{Token: "token", Amount: tok.ToBig()}, TokenOut: "quote"})
	b2 := bookOf(t, c.StateIn)
	ws, errW := floorv2.Sell(&b2, want.Tokens, uint256.Int{})
	if (errA == nil) != (errW == nil) {
		t.Fatalf("Arc native sell: %v, the math: %v", errA, errW)
	}
	if errA == nil {
		if o := new(big.Int).Quo(ws.Out.ToBig(), scale); sold.TokenAmountOut.Amount.Cmp(o) != 0 {
			t.Errorf("Arc native sell out: %v, want %v", sold.TokenAmountOut.Amount, o)
		}
	}
	// the reserve after the buy: the bid money and the money in place, at 6 decimals
	arc.UpdateBalance(pool.UpdateBalanceParams{SwapInfo: got.SwapInfo})
	mh := bk.MoneyHeld()
	if r0 := arc.Info.Reserves[0]; r0.Cmp(new(big.Int).Quo(mh.ToBig(), scale)) != 0 {
		t.Errorf("Arc native reserve: %v, want %v", r0, new(big.Int).Quo(mh.ToBig(), scale))
	}
}
