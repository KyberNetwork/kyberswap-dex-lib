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

// maxTries bounds each half of a search: by then the output hardly moves with the input.
const maxTries = 32

func (q *quoted) delivers(want *uint256.Int) bool { return q.res != nil && !q.res.AmountOut.Lt(want) }

// exactOut finds an input that delivers want on the exact-in swap quote, the only one the pair has, starting from guess:
// the input returned delivers want and the one just below it does not. The pair can refuse inputs between two it accepts,
// so a refusal bounds nothing. When no input found delivers want, the one that delivers most is returned, with no quote
// when the pair accepts none.
func exactOut(want, guess *uint256.Int, quote func(in *uint256.Int) *sdk.SwapResult) quoted {
	short, x := quoted{}, accepted(guess, quote)
	if x.res == nil {
		return x
	}
	refused := *u256.U2Pow128 // the smallest input found refused past x
	for tries := 0; !x.delivers(want); tries++ {
		if tries > maxTries {
			return x
		}
		// what is missing at x's price, and an eighth more; then less and less of it, short of what is refused
		var missing, least, step uint256.Int
		missing.MulDivOverflow(&x.in, step.Sub(want, &x.res.AmountOut), &x.res.AmountOut)
		missing.AddUint64(&missing, 1)
		least.Rsh(&missing, 7)
		next := quoted{}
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
		if next.res == nil {
			return x
		}
		if refused.Lt(&next.in) {
			refused = *u256.U2Pow128
		}
		short, x = x, next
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
