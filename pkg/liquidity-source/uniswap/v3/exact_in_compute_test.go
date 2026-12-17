package uniswapv3

import (
	"math/rand/v2"
	"testing"

	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

// randomU256 is a random value of up to bits bits, often a round or extreme one.
func randomU256(r *rand.Rand, bits int) uint256.Int {
	var x uint256.Int
	for i := range x {
		x[i] = r.Uint64()
	}
	x.Rsh(&x, uint(256-r.IntN(bits+1)))
	switch r.IntN(8) {
	case 0:
		x.Clear()
	case 1:
		x.SetOne()
	}
	return x
}

// computeStep gives ComputeSwapStep's next price, amountIn plus fee and amountOut, error included, for steps that
// share their start, target and liquidity, steps that share only their target and liquidity, steps that share
// nothing, any amount left (those at 2^255 and up read as an exact output, small ones included) and any fee.
func TestComputeStepMatchesComputeSwapStep(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 11))
	l := newExactInLoop(deepFullRangePool(t), true)
	var minP, maxP uint256.Int
	minP.Set(MinSqrtRatioU256)
	maxP.Set(MaxSqrtRatioU256)
	price := func() uint256.Int {
		x := randomU256(r, 160)
		if x.Lt(&minP) {
			x.Add(&x, &minP)
		}
		if !x.Lt(&maxP) {
			x.Sub(&maxP, uint256.NewInt(1))
		}
		return x
	}
	for range 4000 {
		cur, target, liq := price(), price(), randomU256(r, 128)
		if r.IntN(10) == 0 {
			target = cur
		}
		fee := FeeAmount([]int{0, 1, 100, 500, 3000, 10000, 999999}[r.IntN(7)])
		for range 1 + r.IntN(8) { // the same step at several amounts left, as a quoter's inputs resume it
			rem := randomU256(r, 256)
			if r.IntN(3) > 0 {
				rem = randomU256(r, 200)
			} else if r.IntN(2) == 0 { // a small exact output: a negative amount left
				small := randomU256(r, 100)
				rem.Sub(new(uint256.Int), &small)
			}
			if r.IntN(4) == 0 { // another start toward the same target at the same liquidity
				cur = price()
			}
			var wNext, wIn, wOut, wFee, gNext, gInFee, gOut uint256.Int
			werr := ComputeSwapStep(&cur, &target, &liq, &rem, fee, &wNext, &wIn, &wOut, &wFee)
			gerr := l.computeStep(&cur, &target, &liq, &rem, fee, &gNext, &gInFee, &gOut)
			what := []any{"cur", cur.Dec(), "target", target.Dec(), "liq", liq.Dec(), "rem", rem.Dec(), "fee", fee}
			if werr != nil {
				require.EqualError(t, gerr, werr.Error(), what...)
				continue
			}
			require.NoError(t, gerr, what...)
			wIn.Add(&wIn, &wFee)
			require.Equal(t, wNext, gNext, what...)
			require.Equal(t, wIn, gInFee, what...)
			require.Equal(t, wOut, gOut, what...)
		}
	}
}

// FuzzComputeStep checks computeStep against ComputeSwapStep on arbitrary steps, each quoted at two amounts left as a
// quoter's inputs share a step: the second reads the first's cached input to the target.
func FuzzComputeStep(f *testing.F) {
	f.Add(uint64(1), uint64(2), uint64(3), uint64(4), uint64(5), uint64(6), uint16(3000), uint8(96), uint8(90))
	f.Add(uint64(0), uint64(1<<63), uint64(7), uint64(1<<40), uint64(9), uint64(1), uint16(500), uint8(160), uint8(255))
	f.Fuzz(func(t *testing.T, c, tg, lq, r1, r2, mix uint64, feeRaw uint16, priceShift, remShift uint8) {
		l := newExactInLoop(deepFullRangePool(t), true)
		var minP, maxP uint256.Int
		minP.Set(MinSqrtRatioU256)
		maxP.Set(MaxSqrtRatioU256)
		price := func(x uint64) uint256.Int {
			var p uint256.Int
			p.SetUint64(x ^ mix)
			p.Lsh(&p, uint(priceShift)%161)
			if p.Lt(&minP) {
				p.Add(&p, &minP)
			}
			if !p.Lt(&maxP) {
				p.Sub(&maxP, uint256.NewInt(1))
			}
			return p
		}
		cur, target := price(c), price(tg)
		var liq uint256.Int
		liq.SetUint64(lq)
		liq.Lsh(&liq, uint(mix%65))
		fee := FeeAmount(uint64(feeRaw) * 1_000_000 / 65536) // 0 to 999984
		for _, rr := range []uint64{r1, r2} {
			var rem uint256.Int
			rem.SetUint64(rr)
			rem.Lsh(&rem, uint(remShift))
			var wNext, wIn, wOut, wFee, gNext, gInFee, gOut uint256.Int
			werr := ComputeSwapStep(&cur, &target, &liq, &rem, fee, &wNext, &wIn, &wOut, &wFee)
			gerr := l.computeStep(&cur, &target, &liq, &rem, fee, &gNext, &gInFee, &gOut)
			if werr != nil {
				if gerr == nil || gerr.Error() != werr.Error() {
					t.Fatalf("err %v, want %v", gerr, werr)
				}
				continue
			} else if gerr != nil {
				t.Fatalf("err %v, want none", gerr)
			}
			wIn.Add(&wIn, &wFee)
			if wNext != gNext || wIn != gInFee || wOut != gOut {
				t.Fatalf("cur %s target %s liq %s rem %s fee %d: got %s %s %s want %s %s %s", cur.Dec(), target.Dec(),
					liq.Dec(), rem.Dec(), fee, gNext.Dec(), gInFee.Dec(), gOut.Dec(), wNext.Dec(), wIn.Dec(), wOut.Dec())
			}
		}
	})
}
