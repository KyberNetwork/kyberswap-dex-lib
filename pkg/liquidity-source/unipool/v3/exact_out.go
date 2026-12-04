package unipoolv3

import (
	"github.com/holiman/uint256"

	sdk "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/unipool/v3/internal/unipoolv3"
	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// quoted is an input of the pair's exact-in swap and what the swap does, nil when the pair refuses it.
type quoted struct {
	in  uint256.Int
	res *sdk.SwapResult
}

// exactOut searches an input that delivers want, on the exact-in swap itself: the pair has no exact-out one. quote is
// that swap, and guess an input to start from.
//
// The pair may refuse an input between two it accepts (its spread check rounds), so no refusal bounds the search once
// an input that delivers is known: the input returned delivers want, and the one just below it does not, short or
// refused. When the pair accepts no input that delivers want, the largest accepted one found is returned; nil when it
// accepts none.
func exactOut(want, guess *uint256.Int, quote func(in *uint256.Int) *sdk.SwapResult) quoted {
	x := accepted(guess, quote)
	if x.res == nil {
		return x
	}
	// lo does not deliver (0 does not); hi delivers, or is refused while no input is known to deliver. short is the
	// largest accepted input known to fall short.
	var lo uint256.Int
	var short quoted
	hi := quoted{in: *u256.U2Pow128}
	var gap, step, rise uint256.Int
	for probes := 0; ; probes++ {
		switch {
		case x.res != nil && !x.res.AmountOut.Lt(want):
			hi = x
		case x.res != nil:
			lo, short = x.in, x
		case hi.res != nil:
			lo = x.in
		default:
			hi = x
		}
		gap.Sub(&hi.in, &lo)
		if gap.Eq(u256.U1) {
			break
		}
		var shortOut uint256.Int
		if short.res != nil {
			shortOut = short.res.AmountOut
		}
		if hi.res == nil {
			// at the price of short, and a little more
			step.MulDivOverflow(&short.in, rise.Sub(want, &shortOut), &shortOut)
			step.Add(&step, rise.Rsh(&step, 3))
			step.AddUint64(&step, 1)
			if !step.Lt(&gap) {
				// past an input the pair refuses: want is out of reach, an input near the last accepted one will do
				if gap.Lt(rise.Rsh(&lo, 10)) {
					break
				}
				step.Rsh(&gap, 1)
			}
			x.in.Add(&lo, &step)
		} else {
			// back along the line through both outputs, at least one unit of output
			step.Sub(&hi.in, &short.in)
			rise.Sub(&hi.res.AmountOut, &shortOut)
			excess := new(uint256.Int).Sub(&hi.res.AmountOut, want)
			if excess.IsZero() {
				excess.SetOne()
			}
			step.MulDivOverflow(&step, excess, &rise)
			if half := rise.Rsh(&gap, 1); step.Gt(half) || probes > 32 {
				step.Set(half)
			} else if step.IsZero() {
				step.SetOne()
			}
			x.in.Sub(&hi.in, &step)
		}
		x.res = quote(&x.in)
	}
	if hi.res != nil {
		return hi
	}
	return short
}

// accepted is guess, or the nearest input the pair accepts among its halves and doubles.
func accepted(guess *uint256.Int, quote func(in *uint256.Int) *sdk.SwapResult) quoted {
	x := quoted{in: *guess, res: quote(guess)}
	for shift := uint(1); x.res == nil && shift < 128; shift++ {
		if x.in.Rsh(guess, shift); !x.in.IsZero() {
			x.res = quote(&x.in)
		}
		if x.res == nil {
			if x.in.Lsh(guess, shift); x.in.BitLen() <= 128 {
				x.res = quote(&x.in)
			}
		}
	}
	return x
}
