package efficientprop

import (
	"sort"

	"github.com/holiman/uint256"
	"github.com/pkg/errors"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/ladder"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// ErrBelowFirstPoint: the amount is under the smallest size the listing filled at the refresh, and the listing may
// refuse any less (its minimum fill). A larger amount may fill, which pool.ErrSwapAmountBelowMin tells callers.
var ErrBelowFirstPoint = errors.WithMessage(pool.ErrSwapAmountBelowMin,
	"efficient-prop: amount below the smallest sampled size")

// ErrCreditStep: the amount is between the last size a credit listing's pool pays from its own tokens and the first it
// pays through its lender, where neither point bounds the fill (Credit). A larger amount fills through the lender, so
// it wraps pool.ErrSwapAmountBelowMin too.
var ErrCreditStep = errors.WithMessage(pool.ErrSwapAmountBelowMin,
	"efficient-prop: amount between the custody and the credit route")

// maxLadderRungs is the maximum number of interior rung boundaries in PropAMMFront._ladder (1 first tier + up to 16
// rungs => at most 17 levels, so any input strictly below the top completes at most 16 levels). Completing each level
// charges ceil(part * D / q) input units, wasting strictly less than 1 input unit per completed level.
const maxLadderRungs = 16

// curve is one direction's ladder as the simulator walks it: point k is what the door's quote paid, y[k], for an
// input of x[k] at the refresh block.
//
// The front fills a listing by walking its quote's levels from the side's place (PropAMMFront._ladder), each level's
// rate q_j non-increasing, and floors the output once (n / D). Completing level j charges need_j = ceil(part_j * D / q_j)
// = u_j + eps_j input units where u_j = part_j * D / q_j and 0 <= eps_j < 1. Letting F(z) be the ideal continuous
// concave piecewise-linear scaled output with exact level widths u_j and E_k = sum_{j<k} eps_j, every integer input x
// with k = k(x) completed levels satisfies N(x) = F(x - E_k) exactly and Y(x) = floor(F(x - E_k) / D).
//
// Because 0 <= E_k - E_{k0} < k - k0 <= maxLadderRungs (16) for every x strictly inside a span (x0, x1), shifting the
// chord input offset down by maxLadderRungs (returning y0 when x - x0 <= maxLadderRungs, else
// y0 + floor((x - x0 - maxLadderRungs) * dy / dx)) guarantees by Jensen's inequality on concave F that
// (1 - lambda)*(x0 - E_{k0}) + lambda*(x1 - E_{k1}) <= x - E_k, hence curve.quote(x) <= Y(x) for every input x on
// every listing kind (plain, fenced PRINT/SESSION, credit, and window minimums over multiple samples).
//
// The simulator still checks the points: a span whose neighbours are not consistent with a shifted-concave ladder
// output (allowing up to maxLadderRungs input units of ceil waste per span plus output flooring) quotes the point
// below it, which only ever lowers the quote. Under the first point it quotes nothing (the listing's minimum fill),
// and past the last nothing (a fill is all or nothing, and the door refused the next size sampled or none was sampled).
//
// On a listing with a credit mode, points from `from` on (Credit.From) are sizes charged as a route through a lender,
// and those before it sizes the pool's own tokens pay: the span between the two (span from, where 0 < from < m) quotes
// nothing, since the route's output need not continue the custody's. Its slope still judges the spans beside it,
// which only turns their chords off.
type curve struct {
	x, y []uint256.Int
	// chord[k] is span k's verdict, from point k-1 to point k; chord[0], under the first point, is never on.
	chord []bool
	// from is the index of the first point charged as a route through a lender (Credit.From); m where none is
	from int
}

// newCurve is the curve of points, from as Credit.From has it (len(points) on a listing with no credit mode).
func newCurve(points []Point, from int) (curve, error) {
	m := len(points)
	if m > maxLadderPoints || from < 0 || from > m {
		return curve{}, ErrInvalidState
	}
	c := curve{x: make([]uint256.Int, m), y: make([]uint256.Int, m), chord: make([]bool, m), from: from}
	for k, p := range points {
		if p[0] == nil || p[1] == nil || p[0].IsZero() || p[1].IsZero() ||
			p[0].BitLen() > maxPointBits || p[1].BitLen() > maxPointBits {
			return curve{}, ErrInvalidState
		}
		if k > 0 && (!p[0].Gt(&c.x[k-1]) || p[1].Lt(&c.y[k-1])) {
			return curve{}, ErrInvalidState
		}
		c.x[k].Set(p[0])
		c.y[k].Set(p[1])
	}
	for k := 1; k < m; k++ {
		// span 1 is judged against the slope from the origin too: a start a fixed cost holds down is no concave one
		c.chord[k] = !c.steeper(k, k-1) && (k == m-1 || !c.steeper(k+1, k))
	}
	return c, nil
}

// steeper reports whether span a, the later, is steeper than span b by more than the floors of the outputs and up to
// maxLadderRungs input units of rung-boundary ceil waste in span b explain: for any PropAMMFront._ladder,
// (dy_a - 1) / dx_a < (dy_b + 1) / (dx_b - maxLadderRungs) whenever dx_b > maxLadderRungs. That is
// (dy_a - 1) * (dx_b - maxLadderRungs) > (dy_b + 1) * dx_a. Every amount is below 2^maxPointBits, so neither product
// leaves 256 bits.
func (c *curve) steeper(a, b int) bool {
	var dxa, dya, dxb, dyb, one uint256.Int
	c.segment(a, &dxa, &dya)
	c.segment(b, &dxb, &dyb)
	if dya.IsZero() || dxb.CmpUint64(maxLadderRungs) <= 0 {
		return false
	}
	one.SetOne()
	dya.Sub(&dya, &one)
	dyb.Add(&dyb, &one)
	dxb.SubUint64(&dxb, maxLadderRungs)
	return dya.Mul(&dya, &dxb).Gt(dyb.Mul(&dyb, &dxa))
}

// segment is span k's run and rise: from the origin for k = 0.
func (c *curve) segment(k int, dx, dy *uint256.Int) {
	dx.Set(&c.x[k])
	dy.Set(&c.y[k])
	if k > 0 {
		dx.Sub(dx, &c.x[k-1])
		dy.Sub(dy, &c.y[k-1])
	}
}

// quote sets out to what a fill of amount pays: exact at a sampled point, the floored chord or the point below
// between two, nothing outside the sampled range nor across a credit listing's step.
func (c *curve) quote(amount, out *uint256.Int) error {
	m := len(c.x)
	if m == 0 {
		return ladder.ErrNoQuote
	}
	if amount.Gt(&c.x[m-1]) {
		return ladder.ErrAmountInTooLarge
	}
	k := sort.Search(m, func(i int) bool { return !c.x[i].Lt(amount) })
	if c.x[k].Eq(amount) {
		out.Set(&c.y[k])
		return nil
	}
	if k == 0 {
		return ErrBelowFirstPoint
	}
	if k == c.from {
		return ErrCreditStep
	}
	x0, y0 := &c.x[k-1], &c.y[k-1]
	if !c.chord[k] {
		out.Set(y0)
		return nil
	}
	var dx, dy, t uint256.Int
	t.Sub(amount, x0)
	if t.CmpUint64(maxLadderRungs) <= 0 {
		out.Set(y0)
		return nil
	}
	t.SubUint64(&t, maxLadderRungs)
	dx.Sub(&c.x[k], x0)
	dy.Sub(&c.y[k], y0)
	t.Mul(&t, &dy) // both below 2^maxPointBits
	t.Div(&t, &dx)
	out.Add(&t, y0)
	return nil
}

// routes is whether a fill of amount, one quote answers, is a routed one: at or past the first routed point.
func (c *curve) routes(amount *uint256.Int) bool {
	return c.from < len(c.x) && !amount.Lt(&c.x[c.from])
}
