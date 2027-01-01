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
// nothing, since the route's output need not continue the custody's. Nor does it judge the spans beside it: a route
// takes its fee on the whole amount, so the step into it is far flatter than the route itself.
type curve struct {
	x, y []uint256.Int
	// chord[k] is span k's verdict, from point k-1 to point k; chord[0], under the first point, is never on.
	chord []bool
	// from is the index of the first point charged as a route through a lender (Credit.From); m where none is
	from int
	// stepGas, when non-empty, is each point's execution gas from Credit.StepGas (len == m). A size between two points
	// of different charges pays the chord, as the front's walk runs on whatever the lender's step is (gasAt).
	stepGas []int64
	// stepGap, when non-empty, marks the points k (len == m) whose span (k-1, k) quotes nothing (Credit.StepGaps).
	stepGap []bool
}

// newStepCurve is the curve of points, from as Credit.From has it (len(points) on a listing with no credit mode), with
// optional per-point execution gas (Credit.StepGas) and explicit interior step gaps (Credit.StepGaps).
func newStepCurve(points []Point, from int, stepGas []int64, stepGaps []int) (curve, error) {
	m := len(points)
	if m > maxLadderPoints || from < 0 || from > m || (len(stepGas) != 0 && len(stepGas) != m) {
		return curve{}, ErrInvalidState
	}
	c := curve{x: make([]uint256.Int, m), y: make([]uint256.Int, m), chord: make([]bool, m), from: from}
	if len(stepGas) > 0 {
		c.stepGas = make([]int64, m)
		for k, g := range stepGas {
			if g <= 0 {
				return curve{}, ErrInvalidState
			}
			c.stepGas[k] = g
		}
	}
	if len(stepGaps) > 0 {
		c.stepGap = make([]bool, m)
		for _, k := range stepGaps {
			if k <= 0 || k >= m {
				return curve{}, ErrInvalidState
			}
			c.stepGap[k] = true
		}
	}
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
		c.chord[k] = !c.steepens(k) && (k == m-1 || c.isStepGap(k+1) || !c.steepens(k+1))
	}
	return c, nil
}

// steepens reports whether span k is steeper than what comes before it (b: the span before; for span 1 and for the
// first span behind a step, the average rate from the origin to its start, which no later rate of a concave ladder is
// above) by more than the floors of the outputs and up to maxLadderRungs input units of rung-boundary ceil waste in b
// explain: for any PropAMMFront._ladder, (dy_k - 1) / dx_k < (dy_b + 1) / (dx_b - maxLadderRungs) whenever
// dx_b > maxLadderRungs. That is (dy_k - 1) * (dx_b - maxLadderRungs) > (dy_b + 1) * dx_k, and 2 for each 1 on a
// route, whose fee floors its output once more. Every amount is below 2^maxPointBits, so neither product leaves 256
// bits.
func (c *curve) steepens(k int) bool {
	var dxa, dya, dxb, dyb, floors uint256.Int
	c.segment(k, &dxa, &dya)
	if c.isStepGap(k - 1) {
		dxb.Set(&c.x[k-1])
		dyb.Set(&c.y[k-1])
	} else {
		c.segment(k-1, &dxb, &dyb)
	}
	floors.SetOne()
	if k > c.from {
		floors.SetUint64(2)
	}
	if !dya.Gt(&floors) || dxb.CmpUint64(maxLadderRungs) <= 0 {
		return false
	}
	dya.Sub(&dya, &floors)
	dyb.Add(&dyb, &floors)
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
	if c.isStepGap(k) {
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

// isStepGap reports whether span (x[k-1], x[k]) quotes nothing: the one into the credit route, or a marked one.
func (c *curve) isStepGap(k int) bool {
	return k == c.from || k > 0 && k < len(c.stepGap) && c.stepGap[k]
}

// gasAt returns the per-point step gas for an amount accepted by quote, or (0, false) if StepGas is unset. Between two
// points it is the higher of theirs: which side of the change a size is on isn't known, and with the lower its fill could
// run out of gas.
func (c *curve) gasAt(amount *uint256.Int) (int64, bool) {
	if len(c.stepGas) == 0 {
		return 0, false
	}
	k := sort.Search(len(c.x), func(i int) bool { return !c.x[i].Lt(amount) })
	if k >= len(c.stepGas) {
		return 0, false
	}
	if k > 0 && !c.x[k].Eq(amount) {
		return max(c.stepGas[k-1], c.stepGas[k]), true
	}
	return c.stepGas[k], true
}

// readStart is the first point whose fill reads a lender before the pool pays its own tokens, where the point before it is
// one the pool's own swap pays without that read (ownRoute), by the points' gas (Credit.StepGas); 0 where none is.
func readStart(stepGas []int64, ownRoute int64) int {
	for k := 1; k < len(stepGas); k++ {
		if stepGas[k-1] == ownRoute && stepGas[k] > ownRoute {
			return k
		}
	}
	return 0
}

// regimes splits [start, end] (inclusive) into contiguous sub-ranges with no interior step gaps.
func (c *curve) regimes(start, end int) [][2]int {
	if start > end || start < 0 || end >= len(c.x) {
		return nil
	}
	var out [][2]int
	lo := start
	for k := start + 1; k <= end; k++ {
		if c.isStepGap(k) {
			out = append(out, [2]int{lo, k - 1})
			lo = k
		}
	}
	return append(out, [2]int{lo, end})
}
