package oortprop

import (
	"github.com/KyberNetwork/int256"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

type curve struct {
	snapshot         Snapshot
	inv              invariant
	forward, reverse pair
}

type pair struct {
	capacity, reserveOut uint256.Int
	weightIn, weightOut  uint256.Int
	x, y                 uint256.Int
	initial              level
}

func (s *Snapshot) validate() error {
	if !s.Parameters.valid() {
		return errInvalidCurve
	}
	if s.Decimals0 > 18 || s.Decimals1 > 18 || s.Oracle.PriceE6 >= 1<<40 ||
		s.Reserve0.Gt(big256.UMaxU112) || s.Reserve1.Gt(big256.UMaxU112) ||
		s.Fees.TotalUnits.IsZero() != (s.Reserve0.IsZero() && s.Reserve1.IsZero()) {
		return errInvalidSnapshot
	}
	return s.Fees.validate()
}

func prepareCurve(s Snapshot) (curve, error) {
	if err := s.validate(); err != nil {
		return curve{}, err
	}
	return buildCurve(s), nil
}

func buildCurve(s Snapshot) curve {
	c := curve{snapshot: s}
	// A disabled pool is a valid observation. Leave both output reserves zero.
	if s.Oracle.PriceE6 == 0 || s.Oracle.SpreadPPM > 10_000 || s.Fees.TotalUnits.IsZero() {
		return c
	}
	a, b := s.weights()
	c.inv = newInvariant(s.Parameters, s.Oracle.SpreadPPM)
	c.forward = newPair(&c.inv, s.Reserve0, s.Reserve1, a, b)
	c.reverse = newPair(&c.inv, s.Reserve1, s.Reserve0, b, a)
	return c
}

// One token atom has a value of at most 80 bits, after cancelling powers of ten.
func (s *Snapshot) weights() (uint256.Int, uint256.Int) {
	return s.weightsAt(s.Oracle.PriceE6)
}

func (s *Snapshot) weightsAt(priceE6 uint64) (uint256.Int, uint256.Int) {
	price := uint256.Int{priceE6}
	if 6+s.Decimals0 >= s.Decimals1 {
		return price, *big256.TenPow(6 + s.Decimals0 - s.Decimals1)
	}
	return mul(price, *big256.TenPow(s.Decimals1 - 6 - s.Decimals0)), *big256.U1
}

func newPair(c *invariant, in, out, a, b uint256.Int) pair {
	x, y := mul(in, a), mul(out, b)
	return pair{
		capacity: sub(*big256.UMaxU112, in), reserveOut: out,
		weightIn: a, weightOut: b, x: x, y: y, initial: c.level(x, y),
	}
}

func (c *curve) pair(zeroForOne bool) *pair {
	if zeroForOne {
		return &c.forward
	}
	return &c.reverse
}

// finalLambda chooses the branch at the end of the trade. At the diagonal
// compare exact levels because the initial and final slopes can differ.
func (p *pair) finalLambda(c *invariant, w uint256.Int, exactIn bool) (uint256.Int, error) {
	if exactIn && w.Gt(&p.y) {
		edge := c.level(add(p.x, w), uint256.Int{})
		if !p.initial.atLeast(&edge) {
			return uint256.Int{}, errQuoteUnavailable
		}
	} else if p.x.Lt(&p.y) && c.left != c.right {
		var t uint256.Int
		if exactIn {
			t = add(p.x, w)
		} else {
			t = sub(p.y, w)
		}
		diagonal := c.level(t, t)
		if (exactIn && p.initial.atLeast(&diagonal)) || (!exactIn && diagonal.atLeast(&p.initial)) {
			return c.left, nil
		}
	}
	return c.right, nil
}

// quoteAmount computes the raw PairQuoteMath result before rebate checks.
// Only a settled quote is executable.
func (c *curve) quoteAmount(zeroForOne bool, amount uint256.Int, exactIn bool) (uint256.Int, error) {
	stops := c.snapshot.Pauses
	p := c.pair(zeroForOne)
	if stops.Paused || (zeroForOne && stops.ZeroForOne) || (!zeroForOne && stops.OneForZero) ||
		amount.IsZero() || p.reserveOut.IsZero() {
		return uint256.Int{}, errQuoteUnavailable
	}
	specified, weight := p.weightIn, p.weightOut
	maxAmount, limit := p.capacity, p.reserveOut
	if !exactIn {
		specified, weight = weight, specified
		maxAmount, limit = limit, maxAmount
	}
	if amount.Gt(&maxAmount) {
		return uint256.Int{}, errQuoteUnavailable
	}
	w := mul(amount, specified)
	if !exactIn {
		required := mul(*big256.U1000, w)
		available := mul(uint256.Int{1003}, mul(limit, weight))
		if required.Gt(&available) {
			return uint256.Int{}, errQuoteUnavailable
		}
	}
	r, err := p.finalLambda(&c.inv, w, exactIn)
	if err != nil {
		return uint256.Int{}, err
	}
	terms := p.rateTerms(&c.inv, w, r, exactIn)
	rate := terms.rate(&c.inv, exactIn)
	den := mul(q124, weight)
	var n uint256.Int
	if _, overflow := n.MulDivOverflow(&w, &rate, &den); overflow || n.Gt(&limit) {
		return uint256.Int{}, errQuoteUnavailable
	}
	// The exact remainder is below den < 2^204. Subtracting the low
	// words of the two products therefore recovers it without a second division.
	rem := sub(mul(w, rate), mul(n, den))
	gap := sub(den, rem)
	tolerance := mul(uint256.Int{121}, w)
	high := gap.Lt(&tolerance)
	if high {
		if n == limit {
			return uint256.Int{}, errQuoteUnavailable
		}
		n.AddUint64(&n, 1)
	}
	if !n.IsZero() && (rem.Lt(&tolerance) || high) {
		paid, sent := amount, n
		if !exactIn {
			paid, sent = sent, paid
		}
		next := c.inv.level(add(p.x, mul(paid, p.weightIn)), sub(p.y, mul(sent, p.weightOut)))
		if next.atLeast(&p.initial) {
			return n, nil
		}
		if exactIn {
			n.SubUint64(&n, 1)
		}
	}
	if !exactIn {
		if n == limit {
			return uint256.Int{}, errQuoteUnavailable
		}
		n.AddUint64(&n, 1)
	}
	if n.IsZero() {
		return uint256.Int{}, errQuoteUnavailable
	}
	return n, nil
}

func (c *curve) quoteExactIn(zeroForOne bool, amount uint256.Int) (quoteResult, error) {
	return c.quote(zeroForOne, amount, true)
}

// quoteExactOut models PairPool.quoteExactOut. A route that executes exact
// input must evaluate quoteExactIn on the resulting input to capture surplus.
func (c *curve) quoteExactOut(zeroForOne bool, amount uint256.Int) (quoteResult, error) {
	return c.quote(zeroForOne, amount, false)
}

func (c *curve) quote(zeroForOne bool, amount uint256.Int, exactIn bool) (quoteResult, error) {
	other, err := c.quoteAmount(zeroForOne, amount, exactIn)
	if err != nil {
		return quoteResult{}, err
	}
	in, out := amount, other
	if !exactIn {
		in, out = out, in
	}
	p := c.pair(zeroForOne)
	fee := int256.Int(sub(mul(in, p.weightIn), mul(out, p.weightOut)))
	next := c.snapshot
	next.Fees, err = next.Fees.allocate(fee, add(p.x, p.y))
	if err != nil {
		return quoteResult{}, err
	}
	// quoteAmount already checked uint112 capacity and output liquidity.
	if zeroForOne {
		next.Reserve0 = add(next.Reserve0, in)
		next.Reserve1 = sub(next.Reserve1, out)
	} else {
		next.Reserve1 = add(next.Reserve1, in)
		next.Reserve0 = sub(next.Reserve0, out)
	}
	return quoteResult{AmountIn: in, AmountOut: out, FeeValue: fee, Next: next}, nil
}
