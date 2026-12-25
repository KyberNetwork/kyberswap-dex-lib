package floorv2

import (
	"encoding/json"
	"math/big"
	"math/rand"
	"testing"
)

// The helpers against exact big-integer arithmetic (tests only), and random buy / sell chains from every golden state:
// quote conserved to the unit (book money + fees paid out + first-time money, which the program splits after the walk, moves by exactly paid / −out), tokens conserved, a refusal moves
// nothing, Check holds, quotes equal trades.

func bi(u U) *big.Int { return u.ToBig() }

func rdiv(num, den *big.Int, r Round) *big.Int {
	q, m := new(big.Int).QuoRem(num, den, new(big.Int))
	if r == Up && m.Sign() != 0 {
		q.Add(q, big.NewInt(1))
	}
	return q
}

func randU(rng *rand.Rand, bits int) U {
	var z U
	for i := 0; i < 4; i++ {
		z[i] = rng.Uint64()
	}
	z.Rsh(&z, uint(256-(1+rng.Intn(bits))))
	return z
}

var lim128 = new(big.Int).Lsh(big.NewInt(1), 128)

func check128(t *testing.T, name string, got U, err error, want *big.Int) {
	t.Helper()
	if want.Cmp(lim128) >= 0 {
		if err == nil {
			t.Fatalf("%s: want Overflow, got %s", name, got.Dec())
		}
		return
	}
	if err != nil || bi(got).Cmp(want) != 0 {
		t.Fatalf("%s: got %s (%v) want %s", name, got.Dec(), err, want)
	}
}

func TestHelpersAgainstBig(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	p72, p144 := new(big.Int).Lsh(big.NewInt(1), 72), new(big.Int).Lsh(big.NewInt(1), 144)
	for i := 0; i < 20000; i++ {
		r := Round(i & 1)
		l, m := randU(rng, 128), randU(rng, 64)
		lo, hi := randU(rng, 127), randU(rng, 127)
		if gt(lo, hi) {
			lo, hi = hi, lo
		}
		if isZ(lo) {
			lo = n(1)
		}
		hi = umax(hi, lo)
		d := new(big.Int).Sub(bi(hi), bi(lo))
		v, err := MoneyBetween(l, lo, hi, r)
		check128(t, "MoneyBetween", v, err, rdiv(new(big.Int).Mul(bi(l), d), p72, r))
		v, err = TokensBetween(l, lo, hi, r)
		check128(t, "TokensBetween", v, err, rdiv(new(big.Int).Mul(new(big.Int).Mul(bi(l), d), p72), new(big.Int).Mul(bi(lo), bi(hi)), r))
		v, err = FlatMoneyForTokens(hi, m, r)
		check128(t, "FlatMoneyForTokens", v, err, rdiv(new(big.Int).Mul(bi(m), new(big.Int).Mul(bi(hi), bi(hi))), p144, r))
		v, err = FlatTokensForMoney(hi, m, r)
		check128(t, "FlatTokensForMoney", v, err, rdiv(new(big.Int).Mul(bi(m), p144), new(big.Int).Mul(bi(hi), bi(hi)), r))
		if !isZ(l) {
			lp72 := new(big.Int).Mul(new(big.Int).Mul(bi(l), bi(hi)), p72)
			l72, tp := new(big.Int).Mul(bi(l), p72), new(big.Int).Mul(bi(m), bi(hi))
			v, err = SqrtAfterTokens(l, hi, m)
			check128(t, "SqrtAfterTokens", v, err, rdiv(lp72, new(big.Int).Add(l72, tp), Up))
			if l72.Cmp(tp) > 0 {
				v, err = SqrtAfterBuyingTokens(l, hi, m)
				check128(t, "SqrtAfterBuyingTokens", v, err, rdiv(lp72, new(big.Int).Sub(l72, tp), Up))
			}
		}
		if lt(lo, hi) {
			v, err = LiquidityForTokens(lo, hi, m)
			check128(t, "LiquidityForTokens", v, err, rdiv(new(big.Int).Mul(new(big.Int).Mul(bi(m), bi(lo)), bi(hi)), new(big.Int).Mul(p72, d), Down))
		}
	}
}

func goldenStates(t *testing.T) []Book {
	var out []Book
	for _, c := range loadGolden(t, "book") {
		if c.Fn == "buy" || c.Fn == "sell" {
			out = append(out, bookFromJSON(t, c.StateIn))
		}
	}
	return out
}

func TestRandomChainsFromGoldenStates(t *testing.T) {
	rng := rand.New(rand.NewSource(17))
	for si, start := range goldenStates(t) {
		for run := 0; run < 50; run++ {
			bk := start
			if err := bk.CheckWalked(); err != nil {
				t.Fatalf("state %d: %v", si, err)
			}
			var paidOut U // fee legs other than Backing leave the book
			var trader uint64
			base := add(bk.MoneyHeld(), n(0))
			supply := bk.TokensHeld()
			var in, out, firstTime U // firstTime: first-time money, which the program splits after the walk
			for op := 0; op < 30; op++ {
				before := bk
				if rng.Intn(2) == 0 || trader == 0 {
					g := uint64(1) << uint(rng.Intn(44))
					g += uint64(rng.Int63n(int64(g)))
					q, qerr := QuoteBuy(&bk, n(g))
					r, err := Buy(&bk, n(g), 0)
					if (err == nil) != (qerr == nil) || (err == nil && !same64(q, r)) {
						t.Fatalf("state %d: quote_buy differs from buy", si)
					}
					if err != nil {
						if bk != before {
							t.Fatal("refused buy moved the book")
						}
						continue
					}
					if !eq(r.Gross, add(add(r.Net, FeeTotal(&r.Fees)), r.Refund)) || r.Tokens != r.FromResale+r.FromFirst {
						t.Fatal("buy receipt")
					}
					in = add(in, add(r.Net, FeeTotal(&r.Fees)))
					firstTime = add(firstTime, r.FirstMoney)
					paidOut = add(paidOut, sub(FeeTotal(&r.Fees), r.Fees[LegBacking]))
					trader += r.Tokens
				} else {
					x := 1 + uint64(rng.Int63n(int64(trader)))
					r, err := Sell(&bk, x, zero)
					if err != nil {
						if bk != before {
							t.Fatal("refused sell moved the book")
						}
						continue
					}
					if !eq(r.Out, sub(r.Gross, FeeTotal(&r.Fees))) || !eq(r.Gross, add(add(r.FromF, r.FromK), add(r.FromC, r.FromPlace))) {
						t.Fatal("sell receipt")
					}
					out = add(out, r.Out)
					paidOut = add(paidOut, sub(FeeTotal(&r.Fees), r.Fees[LegBacking]))
					trader -= x - r.Unfilled
				}
				if !eq(add(add(add(bk.MoneyHeld(), paidOut), out), firstTime), add(base, in)) {
					t.Fatalf("state %d op %d: quote not conserved", si, op)
				}
				if !eq(add(bk.TokensHeld(), n(trader)), supply) {
					t.Fatalf("state %d op %d: tokens not conserved", si, op)
				}
				if err := bk.CheckWalked(); err != nil {
					t.Fatalf("state %d op %d: %v", si, op, err)
				}
			}
		}
	}
}

func same64(a, b BookBuy) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
