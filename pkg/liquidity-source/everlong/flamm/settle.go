package everlongflamm

import (
	"slices"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// probeStatus is how one previewSwap answered.
type probeStatus uint8

const (
	statusPriced    probeStatus = 1 // a whole fill, or a fill cut by no more than a rounding
	statusClipped   probeStatus = 2 // the input used falls short of the ask by more than 1 part in 10,000
	statusRefused   probeStatus = 3 // a revert
	statusStarved   probeStatus = 4 // the probe ran out of its gas: it says nothing about the pool
	statusMalformed probeStatus = 5 // an answer that cannot be a fill
)

// settleRule is how a direction's answers become a ladder. ruleEverlong is the shape of the hook family that states
// it (HookFamily.Shape): an output the better of two routes, a curve's and a leverage row's, each labelled by the
// fee it reports. ruleStep takes an output to rise with its input and nothing more, so every span quotes the point
// below it: the shape of a hook of no listed family, which the shared settle vectors pin, though the tracker routes
// no such hook, as no fill of one was measured (gas.go).
type settleRule uint8

const (
	ruleEverlong settleRule = iota
	ruleStep
)

// sampled is one probe of a direction as settle reads it.
type sampled struct {
	ask, used, out, fee *uint256.Int
	status              probeStatus
}

// pairWords are the words of a direction's pool request (`pairRequest`) that settle reads, and on a buy the
// lever-up's top bid (word 6 of the hook's `levState` on that request). Zero: not read.
type pairWords struct {
	band, usdIn, usdOut *uint256.Int
	// legs: heldIn, suppliedIn, postedIn, owedIn, heldOut, suppliedOut, postedOut, owedOut
	legs [8]*uint256.Int
	bid  *uint256.Int
}

// settleIn is one direction to settle.
type settleIn struct {
	probes []sampled // ascending by ask
	words  pairWords
	rule   settleRule
	// tiers are the hook row's spreadWad and spreadDnWad, the labels a leverage fill carries; empty: no row.
	tiers         []*uint256.Int
	rowBand       *uint256.Int // the row's bandWad
	sale          bool         // token 0 is the input
	decIn, decOut uint8
	// trusted: the row passes rowOk at the live band and the pool has exactly two tokens.
	trusted  bool
	curveFee *uint256.Int // the curve route's label at this state; zero: not read

	// roomTest, where set, takes the room test's place, and skipAbove leaves the probe-above test out: controls for
	// the tests that show which of the two keeps a state safe. Unset, settle runs its rule.
	roomTest  func(r *room, p sampled) bool
	skipAbove bool
}

// settled is a direction's ladder: point k pays y[k] for an input of x[k], and flat[k] says the span from point k-1
// to point k quotes y[k-1] where a chord could pass what the pool pays. capped: a larger input fills the top and
// returns the rest.
type settled struct {
	x, y, f []*uint256.Int
	flat    []bool
	capped  bool
}

var (
	wad  = uint256.NewInt(1e18)
	e36  = big256.TenPow(36)
	e16  = uint256.NewInt(1e16)
	one  = uint256.NewInt(1)
	dust = uint256.NewInt(dustOut)
)

func orZero(v *uint256.Int) *uint256.Int {
	if v == nil {
		return new(uint256.Int)
	}
	return v
}

// mulDivCeil is ceil(x*y/d) at full precision; false where it does not fit 256 bits.
func mulDivCeil(x, y, d *uint256.Int) (*uint256.Int, bool) {
	q, overflow := new(uint256.Int).MulDivOverflow(x, y, d)
	if overflow {
		return q, false
	}
	if !new(uint256.Int).MulMod(x, y, d).IsZero() {
		if _, overflow = q.AddOverflow(q, one); overflow {
			return q, false
		}
	}
	return q, true
}

func live(p sampled) bool { return p.status == statusPriced || p.status == statusClipped }

// settle turns a direction's probes into the published ladder, on the raw outputs. Every point is a probe the pool
// priced, and each step only drops a probe or lowers an output, so the ladder never says more than its probes. In
// order:
//
//   - Dust: once a price pays at least dustOut, every price paying less is forgotten. The pool's band test rounds a
//     whole-unit output, so a fill of n units can miss the band by 1/n and small sizes alternate between a price
//     and a refusal.
//   - Room (rule everlong, a row): a tier-labelled probe goes where its output sits within `margin` of either limit
//     of the band at its input. Within its own resolution of an edge the leverage route answers by lottery, and the
//     curve, answering on the pool's wider band, pays less at the sizes between.
//   - Above (rule everlong, a row): the points are taken once from the probes left, and a tier-labelled probe
//     stands only where one of them is a priced probe at least 1/1024 of its input above it, read or not. Where the
//     leverage route stops answering inside its span (its floor, a ceiling on its net between two sizes), it does so
//     in a band far narrower than that. A price past where those points end backs nothing, as no ray of it lowers
//     the points under it, so a tier-labelled probe that ends them, by a fall or as a third label, goes, and the
//     points then run past it.
//   - Points: from the first price, up to a refusal after a price over dust, a size the pool clipped, an output
//     that falls with one label, or a third label.
//   - Cuts: before the first tier-labelled point where the row fails its gate, the pool has another token than the
//     pair, the request did not read, a buy's top bid reads zero (the lever-down's output can jump there), or the
//     labels run tier, curve, tier; with no row, at the first point whose label differs from the first point's.
//   - Spans: across a label change, and over a ladder of one label that may be either route, a span is flat; a
//     flat span's left end is lowered to the ray of its right end where the left end is a tier's, as the curve
//     pays at least that ray below a point it priced. Every point is then lowered to the one above it.
func settle(in settleIn) settled {
	tiers := in.tiers
	isTier := func(f *uint256.Int) bool {
		return slices.ContainsFunc(tiers, func(t *uint256.Int) bool { return f.Cmp(t) == 0 })
	}
	probes := slices.Clone(in.probes)
	for k := range probes {
		probes[k].fee = orZero(probes[k].fee)
	}

	// dust
	if slices.ContainsFunc(probes, func(p sampled) bool { return live(p) && p.out.Cmp(dust) >= 0 }) {
		probes = slices.DeleteFunc(probes, func(p sampled) bool { return live(p) && p.out.Cmp(dust) < 0 })
	}

	rowed := in.rule == ruleEverlong && len(tiers) != 0
	var unread bool
	if rowed {
		// room
		r := newRoom(in)
		unread = r == nil
		if r != nil {
			passes := func(p sampled) bool { return r.passes(p.used, p.out) }
			if in.roomTest != nil {
				passes = func(p sampled) bool { return in.roomTest(r, p) }
			}
			probes = slices.DeleteFunc(probes, func(p sampled) bool { return live(p) && isTier(p.fee) && !passes(p) })
		}
		// above: a tier point stands only on a priced point of the probes left, which the lowering then reaches
		_, _, top := points(probes, isTier)
		probes = slices.DeleteFunc(probes, func(p sampled) bool {
			if in.skipAbove || !live(p) || !isTier(p.fee) {
				return false
			}
			need := new(uint256.Int).Rsh(p.used, aboveShift)
			return top.Lt(need.Add(need, p.used))
		})
	}

	// points, again on the probes the drops leave
	pts, capped, _ := points(probes, isTier)

	// cuts
	n0 := len(pts)
	if in.rule == ruleEverlong && len(pts) != 0 {
		if len(tiers) == 0 {
			if k := slices.IndexFunc(pts, func(q point) bool { return q.f.Cmp(pts[0].f) != 0 }); k >= 0 {
				pts = pts[:k]
			}
		} else {
			var runs []*uint256.Int
			for _, q := range pts {
				if len(runs) == 0 || runs[len(runs)-1].Cmp(q.f) != 0 {
					runs = append(runs, q.f)
				}
			}
			aba := false
			for k := 0; k+2 < len(runs); k++ {
				aba = aba || runs[k].Cmp(runs[k+2]) == 0 && isTier(runs[k])
			}
			if !in.trusted || unread || !in.sale && orZero(in.words.bid).IsZero() || aba {
				if k := slices.IndexFunc(pts, func(q point) bool { return isTier(q.f) }); k >= 0 {
					pts = pts[:k]
				}
			}
		}
	}
	if len(pts) != n0 {
		capped = false
	}

	// spans
	m := len(pts)
	out := settled{x: make([]*uint256.Int, m), y: make([]*uint256.Int, m), f: make([]*uint256.Int, m), flat: make([]bool, m),
		capped: capped}
	for k, q := range pts {
		out.x[k], out.y[k], out.f[k] = q.x, q.y, q.f
	}
	labels := distinct(pts, func(q point) *uint256.Int { return q.f })
	curveFee := orZero(in.curveFee)
	for k := 1; k < m; k++ {
		switch {
		case in.rule == ruleStep:
			out.flat[k] = true
		case len(tiers) == 0:
			out.flat[k] = false
		case labels == 1:
			l := out.f[0]
			out.flat[k] = isTier(l) && (curveFee.IsZero() || curveFee.Cmp(l) == 0)
		default:
			out.flat[k] = out.f[k-1].Cmp(out.f[k]) != 0
		}
	}

	// lowering, from the top
	for k := m - 1; k >= 1; k-- {
		if in.rule != ruleStep && out.flat[k] && isTier(out.f[k-1]) {
			ray, _ := new(uint256.Int).MulDivOverflow(out.y[k], out.x[k-1], out.x[k]) // at most y[k], as x ascends
			if ray.Lt(out.y[k-1]) {
				out.y[k-1] = ray
			}
		}
		if out.y[k].Cmp(out.y[k-1]) < 0 {
			out.y[k-1] = out.y[k]
		}
	}
	s := 0
	for s < m && out.y[s].IsZero() {
		s++
	}
	out.x, out.y, out.f, out.flat = out.x[s:], out.y[s:], out.f[s:], out.flat[s:]
	if len(out.flat) != 0 {
		out.flat[0] = false // the first point covers no span
	}
	return out
}

// point is one point of a ladder as settle takes it: an input, its output and the label it carries.
type point struct{ x, y, f *uint256.Int }

// points takes a direction's points from its probes in order: from the first price, up to a refusal after a price
// over dust, a size the pool clipped, an output that falls with one label (a fall from a tier-labelled point to
// another label is a change of route), or a third label. A refusal before any price over dust starts them again.
// capped: a curve-labelled clip ends them, so a larger input fills there and returns the rest. top is the largest
// input of a priced probe they take, zero where they take none.
func points(probes []sampled, isTier func(*uint256.Int) bool) (pts []point, capped bool, top *uint256.Int) {
	top = new(uint256.Int)
	for _, p := range probes {
		if p.status == statusRefused && (len(pts) == 0 || pts[len(pts)-1].y.Cmp(dust) < 0) {
			pts, capped, top = pts[:0], false, new(uint256.Int)
			continue
		}
		if !live(p) {
			break
		}
		if len(pts) != 0 {
			l := pts[len(pts)-1]
			if p.used.Cmp(l.x) <= 0 {
				capped = p.used.Cmp(l.x) == 0 && p.fee.Cmp(l.f) == 0 && !isTier(l.f)
				break
			}
			// a fall ends the points, but a drop: a fall from a tier point to another label
			if p.out.Cmp(l.y) < 0 && (!isTier(l.f) || p.fee.Cmp(l.f) == 0) {
				break
			}
			if !slices.ContainsFunc(pts, func(q point) bool { return q.f.Cmp(p.fee) == 0 }) && distinct(pts,
				func(q point) *uint256.Int { return q.f }) >= 2 {
				break
			}
		}
		pts = append(pts, point{new(uint256.Int).Set(p.used), new(uint256.Int).Set(p.out), p.fee})
		if p.status == statusPriced && p.used.Cmp(top) > 0 {
			top = p.used
		}
		if p.status == statusClipped {
			capped = !isTier(p.fee)
			break
		}
	}
	return pts, capped, top
}

func distinct[T any](v []T, key func(T) *uint256.Int) int {
	var seen []*uint256.Int
	for _, e := range v {
		if k := key(e); !slices.ContainsFunc(seen, func(s *uint256.Int) bool { return s.Cmp(k) == 0 }) {
			seen = append(seen, k)
		}
	}
	return len(seen)
}

// room is the band test a tier-labelled point must pass with `margin` to spare on both sides, in output units.
type room struct {
	sale          bool
	p36, b        *uint256.Int // token 0's price in token 1 base units per token 0 base unit, 1e36; the band
	need, v, n    *uint256.Int
	decIn, decOut uint8
}

// newRoom reads the request's words for the room test; nil: they read as not read, or are past 256 bits.
func newRoom(in settleIn) *room {
	w := in.words
	usdIn, usdOut, band := orZero(w.usdIn), orZero(w.usdOut), orZero(w.band)
	usd0, usd1, d0, d1 := usdIn, usdOut, in.decIn, in.decOut
	if !in.sale {
		usd0, usd1, d0, d1 = usdOut, usdIn, in.decOut, in.decIn
	}
	leg := func(k int) *uint256.Int { return orZero(w.legs[k]) }
	r := &room{sale: in.sale, p36: new(uint256.Int), decIn: in.decIn, decOut: in.decOut}
	if !usd1.IsZero() {
		num, over0 := new(uint256.Int).MulOverflow(usd0, big256.TenPow(d1))
		den, over1 := new(uint256.Int).MulOverflow(usd1, big256.TenPow(d0))
		if over0 || over1 {
			return nil
		}
		if _, over := r.p36.MulDivOverflow(num, e36, den); over {
			return nil
		}
	}
	var over0, over1 bool
	r.v, over0 = new(uint256.Int).AddOverflow(leg(4), leg(5))
	r.v, over1 = r.v.AddOverflow(r.v, leg(6))
	if over0 || over1 || band.IsZero() || usdIn.IsZero() || usdOut.IsZero() || r.p36.IsZero() ||
		!in.sale && r.v.IsZero() {
		return nil
	}
	r.b = big256.Min(orZero(in.rowBand), band)
	u := uint256.NewInt(1)
	if in.sale {
		u.Div(r.p36, e36).AddUint64(u, 1)
	}
	r.need = new(uint256.Int).Mul(u, big256.U3)
	r.need.AddUint64(r.need, 2)
	idle, over := new(uint256.Int).AddOverflow(leg(0), leg(1))
	if over {
		return nil
	}
	if idle.Lt(leg(3)) {
		idle.Clear()
	} else {
		idle.Sub(idle, leg(3))
	}
	if _, over = idle.MulDivOverflow(idle, e36, r.p36); over {
		return nil
	}
	r.n = idle
	return r
}

// passes reports whether a fill of `used` paying `out` sits `margin` inside both limits of the band.
func (r *room) passes(used, out *uint256.Int) bool {
	lo, under, hi, ok := r.limits(used)
	if !ok {
		return false
	}
	m := r.margin(used, out)
	// out - m >= lo - under, and out + m <= hi
	left, over0 := new(uint256.Int).AddOverflow(out, under)
	need, over1 := new(uint256.Int).AddOverflow(lo, m)
	top, over2 := new(uint256.Int).AddOverflow(out, m)
	return (over0 || !over1 && !left.Lt(need)) && !over2 && !top.Gt(hi)
}

// limits are the least and the most output the band allows at `used`: (1 -/+ b) times its value at the feed. The
// least is lo - under, as a band past 100% puts it below zero. ok false: the value is past 256 bits.
func (r *room) limits(used *uint256.Int) (lo, under, hi *uint256.Int, ok bool) {
	up, overUp := new(uint256.Int).AddOverflow(wad, r.b)
	value, scale := new(uint256.Int), new(uint256.Int)
	var overValue, overScale bool
	if r.sale {
		_, overValue = value.MulOverflow(used, r.p36)
		scale.Mul(e36, wad)
	} else {
		_, overValue = value.MulOverflow(used, e36)
		_, overScale = scale.MulOverflow(r.p36, wad)
	}
	if overUp || overValue || overScale {
		return nil, nil, nil, false
	}
	lo, under = new(uint256.Int), new(uint256.Int)
	if r.b.Gt(wad) {
		// floor(value * (wad - b) / scale) + 1 = 1 - ceil(value * (b - wad) / scale)
		if under, ok = mulDivCeil(value, new(uint256.Int).Sub(r.b, wad), scale); !ok {
			return nil, nil, nil, false
		}
		lo.SetOne()
	} else {
		lo.MulDivOverflow(value, new(uint256.Int).Sub(wad, r.b), scale)
		lo.AddUint64(lo, 1)
	}
	hi, overHi := new(uint256.Int).MulDivOverflow(value, up, scale)
	if overHi {
		hi.SetAllOne()
	}
	return lo, under, hi, true
}

// margin is the room a tier-labelled point needs on each side: the leverage route's own floors (`need`, three base
// units of the pool asset and two units), the feed's rounding bracket, which grows with the size on a sale and
// with the output on a buy, on a buy the lever-down's resolution in the book, and a unit for the floors. A sum or a
// bracket past 256 bits is the largest margin, which no point passes.
func (r *room) margin(used, out *uint256.Int) *uint256.Int {
	m := new(uint256.Int).Set(r.need)
	add := func(v *uint256.Int, over bool) {
		if _, carry := m.AddOverflow(m, v); carry || over {
			m.SetAllOne()
		}
	}
	bracket := new(uint256.Int)
	if r.sale {
		_, over := bracket.MulDivOverflow(used, big256.TenPow(r.decOut), e36)
		add(bracket, over)
	} else {
		book, over := new(uint256.Int).AddOverflow(r.v, r.n)
		add(book.Div(book, e16), over)
		_, over = bracket.MulDivOverflow(out, big256.TenPow(r.decIn), r.p36)
		add(bracket, over)
	}
	add(one, false)
	return m
}

// hookRow is a hook's leverage row, words 27-34 of its `params()`: fixed at construction, so read once per hook.
type hookRow struct {
	spread, spreadDn, upCap, dnCap, ceiling, band, feedGate, upFloor *uint256.Int
}

// tiers are the labels a leverage fill carries; none where the row is zero, a hook with no leverage.
func (r hookRow) tiers() []*uint256.Int {
	if r.spread == nil || r.spread.IsZero() {
		return nil
	}
	return []*uint256.Int{r.spread, orZero(r.spreadDn)}
}

// rowOk is the gate a hook's row passes before its tier-labelled points may stand: a band, both caps on, a lower
// spread of at least minSpreadWad, and each cap inside the band by capMarginWad, at the tighter of the row's band and
// the pool's live one. A row that fails it is routed on the curve's points only.
func rowOk(r hookRow, liveBand *uint256.Int) bool {
	b := big256.Min(orZero(r.band), orZero(liveBand))
	if b.IsZero() || orZero(r.dnCap).IsZero() || orZero(r.upCap).IsZero() ||
		orZero(r.spreadDn).LtUint64(minSpreadWad) {
		return false
	}
	for _, c := range []*uint256.Int{r.dnCap, r.upCap} {
		sum, over0 := new(uint256.Int).AddOverflow(wad, b)
		edge, over1 := new(uint256.Int).MulDivOverflow(c, sum, wad)
		_, over2 := edge.AddOverflow(edge, uint256.NewInt(capMarginWad))
		if over0 || over1 || over2 || edge.Gt(b) {
			return false
		}
	}
	return true
}
