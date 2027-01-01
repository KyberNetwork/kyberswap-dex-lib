package efficientprop

import (
	"slices"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var _ pool.ICalcAmtIn = (*PoolSimulator)(nil)

// partialFillMargin is the part of the largest input a side takes that a partial fill leaves out, one in this many: 100
// parts per million. The door refuses an input a unit past what the side has left, so a leg planned at that size would
// revert its route wherever its share of the route is rounded up. It holds no later hop that is paid more than planned.
const partialFillMargin = 10_000

// CanSwapFrom lists the tokens this listing can pay out when swapping from address.
// Dark, empty, custody-starved (non-routed), and already-filled directions are omitted.
func (s *PoolSimulator) CanSwapFrom(address string) []string {
	i := s.GetTokenIndex(address)
	if i < 0 || !s.canSwap(i) {
		return nil
	}
	return []string{s.Info.Tokens[1-i]}
}

// CanSwapTo lists the tokens this listing accepts as input when swapping into address.
// Dark, empty, custody-starved (non-routed), and already-filled directions are omitted.
func (s *PoolSimulator) CanSwapTo(address string) []string {
	j := s.GetTokenIndex(address)
	if j < 0 || !s.canSwap(1-j) {
		return nil
	}
	return []string{s.Info.Tokens[1-j]}
}

func (s *PoolSimulator) canSwap(in int) bool {
	c := &s.curves[in]
	if len(c.x) == 0 || s.filled[in] {
		return false
	}
	if c.from < len(c.x) {
		return true
	}
	return !c.y[0].Gt(&s.custody[1-in])
}

// CalcAmtIn is the exact-out inverse of CalcAmtOut: it returns the minimal TokenAmountIn for
// which CalcAmtOut delivers at least TokenAmountOut, or a partial fill with
// RemainingTokenAmountOut when liquidity or a swap limit caps the output, a margin under the most the
// side takes (partialFillMargin). Every candidate input is a fill that CalcAmtOut quotes too
// (PoolSimulator.fill), so exact-in pricing, rounding, custody, limits and credit routing apply identically.
func (s *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	in, err := s.side(params.TokenIn, params.TokenAmountOut.Token)
	if err != nil {
		return nil, err
	}
	want := &params.TokenAmountOut.Amount
	if want.IsZero() {
		return nil, ladder.ErrNoQuote
	}
	t := inverse{s: s, c: &s.curves[in], in: in, room: s.room(params.Limit, 1-in)}
	f, err := t.least(want)
	if err != nil {
		return nil, err
	}
	res := &pool.CalcAmtInResult{
		TokenAmountIn: &pool.TokenAmt{Token: params.TokenIn, Amount: f.in},
		Gas:           f.gas,
		SwapInfo:      SwapInfo{Routed: f.routed, GasLimit: s.gasLimit[in]},
	}
	if f.out.Lt(want) {
		res.RemainingTokenAmountOut = &pool.TokenAmt{Token: params.TokenAmountOut.Token}
		res.RemainingTokenAmountOut.Amount.Sub(want, &f.out)
	}
	return res, nil
}

// inverse looks for the inputs of token in whose fills pay an output, where a swap limit leaves room.
type inverse struct {
	s    *PoolSimulator
	c    *curve
	in   int
	room *uint256.Int
}

func (t *inverse) fill(x *uint256.Int) (swapFill, error) { return t.s.fill(t.in, x, t.room) }

// least is the fill of the least input that pays want, or where none does the most a side pays less the margin.
func (t *inverse) least(want *uint256.Int) (swapFill, error) {
	c := t.c
	// the pool's own tokens, then the routed points of a credit listing
	runs := append(c.regimes(0, c.from-1), c.regimes(c.from, len(c.x)-1)...)
	type short struct {
		start int
		top   swapFill
	}
	var shorts []short
	refused := ladder.ErrNoQuote
	for _, run := range runs {
		start, end := run[0], run[1]
		top, err := t.fill(&c.x[start])
		if err != nil {
			refused = err
			continue
		}
		if !top.out.Lt(want) {
			return top, nil
		}
		last := t.top(start, end, &top, want)
		if !top.out.Lt(want) {
			return t.between(start, last, top, want)
		}
		shorts = append(shorts, short{start, top})
	}
	// partial fills, the one that pays most first; a run that the margin leaves no input of has none
	slices.SortStableFunc(shorts, func(a, b short) int { return b.top.out.Cmp(&a.top.out) })
	for i := range shorts {
		var x, margin uint256.Int
		start, top := shorts[i].start, &shorts[i].top.in
		margin.AddUint64(top, partialFillMargin-1) // both below 2^maxPointBits
		margin.Div(&margin, uint256.NewInt(partialFillMargin))
		if x.Sub(top, &margin); x.Lt(&c.x[start]) {
			continue
		}
		f, err := t.fill(&x)
		if err != nil {
			return swapFill{}, err
		}
		last := start
		for last+1 < len(c.x) && !c.x[last+1].Gt(&x) {
			last++
		}
		return t.between(start, last, f, &f.out)
	}
	return swapFill{}, refused
}

// top raises f, the fill of point start, to the largest that is paid up to point end, or the first found that pays
// want, and answers the last point at or under it. Custody or the limit may refuse the rest.
func (t *inverse) top(start, end int, f *swapFill, want *uint256.Int) (last int) {
	x := t.c.x
	if g, err := t.fill(&x[end]); err == nil {
		*f = g
		return end
	}
	hi := end // refused
	for last = start; last+1 < hi; {
		mid := last + (hi-last)/2
		if g, err := t.fill(&x[mid]); err == nil {
			last, *f = mid, g
		} else {
			hi = mid
		}
	}
	bound := x[hi]
	for f.out.Lt(want) {
		var mid uint256.Int
		if mid.Sub(&bound, &f.in); mid.CmpUint64(1) <= 0 {
			break
		}
		mid.Add(mid.Rsh(&mid, 1), &f.in)
		if g, err := t.fill(&mid); err == nil {
			*f = g
		} else {
			bound = mid
		}
	}
	return last
}

// between is the least input from point start on that pays target, which hi does. Each input of that run is paid, a
// larger one no less, and point last is the last at or under hi's.
func (t *inverse) between(start, last int, hi swapFill, target *uint256.Int) (swapFill, error) {
	x := t.c.x
	low, err := t.fill(&x[start])
	if err != nil || !low.out.Lt(target) {
		return low, err
	}
	// the first point that pays it, and the last that doesn't
	for lo, up := start+1, last; lo <= up; {
		mid := lo + (up-lo)/2
		f, err := t.fill(&x[mid])
		if err != nil {
			return swapFill{}, err
		}
		if f.out.Lt(target) {
			low, lo = f, mid+1
		} else {
			hi, up = f, mid-1
		}
	}

	// the least input past low's
	var lo, guess, step, span uint256.Int
	lo.AddUint64(&low.in, 1)
	probe := func(x *uint256.Int) (paid bool, err error) {
		f, err := t.fill(x)
		switch {
		case err != nil:
		case f.out.Lt(target):
			lo.AddUint64(x, 1)
		default:
			hi, paid = f, true
		}
		return paid, err
	}
	// on a flat span, or where the point just pays it, one less doesn't
	if lo.Lt(&hi.in) {
		if paid, err := probe(guess.SubUint64(&hi.in, 1)); err != nil || !paid {
			return hi, err
		}
	}
	// where the chord pays it, then steps that double away from there, and the half of what they leave
	if lo.Lt(&hi.in) {
		var rise, want uint256.Int
		span.Sub(&hi.in, &low.in)
		rise.Sub(&hi.out, &low.out)
		want.Sub(target, &low.out)
		big256.MulDivUp(&guess, &want, &span, &rise)
		down, err := probe(guess.Add(&guess, &low.in)) // past low's by at least one, and at most hi's
		if err != nil {
			return swapFill{}, err
		}
		for step.SetOne(); !span.Sub(&hi.in, &lo).Lt(&step) && lo.Lt(&hi.in); step.Lsh(&step, 1) {
			if down {
				guess.Sub(&hi.in, &step)
			} else {
				guess.SubUint64(guess.Add(&lo, &step), 1)
			}
			if paid, err := probe(&guess); err != nil {
				return swapFill{}, err
			} else if paid != down {
				break
			}
		}
	}
	for lo.Lt(&hi.in) {
		if _, err := probe(guess.Add(guess.Rsh(span.Sub(&hi.in, &lo), 1), &lo)); err != nil {
			return swapFill{}, err
		}
	}
	return hi, nil
}
