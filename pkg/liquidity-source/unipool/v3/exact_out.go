package unipoolv3

import (
	"github.com/holiman/uint256"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// quoted is an input of the pair's exact-in swap and what the swap does with it, nil when the pair refuses it.
type quoted struct {
	in  uint256.Int
	res *sdk.SwapResult
}

// maxTries bounds each half of a search, and the climbs past refusals: by then the output hardly moves with the input.
const maxTries = 32

// hopOctaves is how far below the input climb's smallest step past a refusal goes, the input / 2^hopOctaves.
const hopOctaves = 24

// maxSwaps bounds the swaps one exactOut runs: it is on the quote path. An ask the pair can fill takes
// under 64; one past what it can fill gets the best of the inputs tried.
const maxSwaps = 256

func (q *quoted) delivers(want *uint256.Int) bool { return q.res != nil && !q.res.AmountOut.Lt(want) }

// beats reports whether the pair accepts q and q delivers more than o.
func (q *quoted) beats(o *quoted) bool {
	return q.res != nil && (o.res == nil || q.res.AmountOut.Gt(&o.res.AmountOut))
}

// exactOut finds an input that delivers want on the exact-in swap quote, the only one the pair has, starting from guess:
// the input returned delivers want and the one just below it does not. The pair can refuse inputs between two it accepts,
// so a refusal bounds nothing, and an input a few units below the one returned may deliver want too. When no step toward
// want is accepted, the search climbs to larger inputs the pair accepts (see climb). When no input found delivers want,
// it returns the input that delivers most among those it tries (see mostOut), with no quote when the pair accepts none.
// It runs at most maxSwaps swaps: past them every input reads as refused.
func exactOut(want, guess *uint256.Int, swap func(in *uint256.Int) *sdk.SwapResult) quoted {
	left := maxSwaps
	quote := func(in *uint256.Int) *sdk.SwapResult {
		if left == 0 {
			return nil
		}
		left--
		return swap(in)
	}
	short, x, end, refused := toward(want, guess, quote)
	if x.res == nil {
		return x
	}
	if !x.delivers(want) {
		most := mostOut(x, end, refused, quote)
		if !most.delivers(want) {
			return most
		}
		if short = x; most.in.Lt(&x.in) { // no input below most is known not to deliver, but zero
			short = quoted{}
		}
		x = most
	}

	lo := short.in // does not deliver
	for probes := 0; ; probes++ {
		var gap, half, step, rise, excess, shortOut uint256.Int
		if gap.Sub(&x.in, &lo); gap.Eq(u256.U1) {
			return x
		}
		if short.res != nil {
			shortOut = short.res.AmountOut
		}
		// back along the line through both outputs, at least one unit of output and at most half the way
		if excess.Sub(&x.res.AmountOut, want); excess.IsZero() {
			excess.SetOne()
		}
		step.MulDivOverflow(step.Sub(&x.in, &short.in), &excess, rise.Sub(&x.res.AmountOut, &shortOut))
		if half.Rsh(&gap, 1); step.Gt(&half) || probes > maxTries {
			step = half
		} else if step.IsZero() {
			step.SetOne()
		}
		var y quoted
		y.in.Sub(&x.in, &step)
		y.res = quote(&y.in)
		if y.delivers(want) {
			x = y
			continue
		}
		if lo = y.in; y.res != nil {
			short = y
		}
	}
}

// toward steps from guess toward an input that delivers want. Either x delivers want and short is the last input tried
// before it, or x is where the steps stopped short of want, end is the last input found accepted at or above x and
// refused the smallest input found refused above end. x has no quote when the pair accepts none of the inputs tried.
func toward(want, guess *uint256.Int, quote func(in *uint256.Int) *sdk.SwapResult) (short, x, end quoted,
	refused uint256.Int) {
	refused = *u256.U2Pow128 // the smallest input found refused past x
	if x = accepted(guess, quote); x.res == nil {
		return short, x, x, refused
	}
	for tries, climbs := 0, 0; !x.delivers(want); tries++ {
		next := quoted{}
		if tries <= maxTries {
			// what is missing at x's price, and an eighth more; then less and less of it, short of what is refused
			var missing, least, step uint256.Int
			missing.MulDivOverflow(&x.in, step.Sub(want, &x.res.AmountOut), &x.res.AmountOut)
			missing.AddUint64(&missing, 1)
			least.Rsh(&missing, 7)
			for i := step.Add(&missing, step.Rsh(&missing, 3)); next.res == nil && i.Gt(&least); {
				next.in.Add(&x.in, i)
				if next.in.Lt(&refused) || !i.Lt(&missing) && next.in.BitLen() <= 128 {
					if next.res = quote(&next.in); next.res == nil && next.in.Lt(&refused) {
						refused = next.in
					}
				}
				if i.Gt(&missing) {
					i.Set(&missing)
				} else {
					i.Rsh(i, 1)
				}
			}
		}
		if next.res == nil {
			if climbs++; climbs > maxTries {
				return short, x, x, refused
			}
			if next, end = climb(x, &refused, want, quote); next.res == nil {
				return short, x, end, refused
			}
		}
		if refused.Lt(&next.in) {
			refused = *u256.U2Pow128
		}
		short, x = x, next
	}
	return short, x, x, refused
}

// climb returns an input above x that the pair accepts and that delivers more than x, with no quote when it finds none.
// It is the last input accepted before refused, found by bisection; or else, past that input, the largest of its steps
// by 3/2 then 1 times the input / 2^j, j from 0 to hopOctaves, the pair accepts with more output. Bisection stops at an
// input that delivers want. end is the last input the bisection found accepted. refused is left at the smallest input
// found refused above the input returned, or above end when none is.
func climb(x quoted, refused, want *uint256.Int, quote func(in *uint256.Int) *sdk.SwapResult) (_, end quoted) {
	end = x
	for {
		var gap, mid uint256.Int
		if gap.Sub(refused, &end.in); !gap.Gt(u256.U1) {
			break
		}
		mid.Add(&end.in, gap.Rsh(&gap, 1))
		if res := quote(&mid); res == nil {
			*refused = mid
		} else if end = (quoted{in: mid, res: res}); end.delivers(want) {
			break
		}
	}
	if end.res.AmountOut.Gt(&x.res.AmountOut) {
		return end, end
	}
	above := *u256.U2Pow128 // the smallest step found refused above the last one tried
	for j := 0; j <= hopOctaves && j < end.in.BitLen(); j++ {
		for _, halves := range [2]uint64{3, 2} {
			var step uint256.Int
			step.Rsh(step.Mul(step.Rsh(&end.in, uint(j)), uint256.NewInt(halves)), 1)
			next := quoted{}
			if _, overflow := next.in.AddOverflow(&end.in, &step); step.IsZero() || overflow || next.in.BitLen() > 128 {
				continue
			}
			if next.res = quote(&next.in); next.res == nil {
				above = next.in
			} else if next.res.AmountOut.Gt(&x.res.AmountOut) {
				*refused = above
				return next, end
			}
		}
	}
	return quoted{}, end
}

// mostOut bisects from end, the last input found accepted at or above best, to the last input accepted before refused,
// then steps from the input that delivers most (see steps).
func mostOut(best, end quoted, refused uint256.Int, quote func(in *uint256.Int) *sdk.SwapResult) quoted {
	for lo := end.in; ; {
		var gap uint256.Int
		if gap.Sub(&refused, &lo); !gap.Gt(u256.U1) {
			return steps(best, quote)
		}
		y := quoted{}
		y.in.Add(&lo, gap.Rsh(&gap, 1))
		if y.res = quote(&y.in); y.res == nil {
			refused = y.in
			continue
		}
		if lo = y.in; y.beats(&best) {
			best = y
		}
	}
}

// steps moves from x by steps of 2^k from k = 0, first upward, while a step delivers more: the step doubles after a move and
// halves when it fails on both sides, until a step of one does.
func steps(x quoted, quote func(in *uint256.Int) *sdk.SwapResult) quoted {
	for k, up := 0, true; k >= 0; {
		moved := false
		for _, side := range [2]bool{up, !up} {
			var step, in uint256.Int
			if step.Lsh(u256.U1, uint(k)); side {
				if _, overflow := in.AddOverflow(&x.in, &step); overflow {
					continue
				}
			} else if !x.in.Gt(&step) {
				continue
			} else {
				in.Sub(&x.in, &step)
			}
			if in.BitLen() > 128 {
				continue
			}
			if y := (quoted{in: in, res: quote(&in)}); y.beats(&x) {
				x, up, moved = y, side, true
				break
			}
		}
		if !moved {
			k--
		} else if k < 127 {
			k++
		}
	}
	return x
}

// accepted is guess, or the nearest input the pair accepts among its halves and first doubles.
func accepted(guess *uint256.Int, quote func(in *uint256.Int) *sdk.SwapResult) quoted {
	x := quoted{in: *guess, res: quote(guess)}
	for shift := uint(1); x.res == nil && shift < 128; shift++ {
		if x.in.Rsh(guess, shift); !x.in.IsZero() {
			x.res = quote(&x.in)
		}
		if x.res == nil && shift < 32 {
			if x.in.Lsh(guess, shift); x.in.BitLen() <= 128 {
				x.res = quote(&x.in)
			}
		}
	}
	return x
}
