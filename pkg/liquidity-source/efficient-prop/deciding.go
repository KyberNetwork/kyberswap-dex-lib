package efficientprop

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

// A refresh asks three things of a size: the door's quote, the front's plan and the pool's steps. The plan names what
// the door pays for a size, but not whether the pool's lender lends for it, so it is asked of every size and costs the
// node little. The rest would be asked more often than its answers can differ, so it is asked of a few sizes that
// answer for the others:
//
//   - A pool whose lender lends for a size lends for a smaller one. Between two sizes that the door fills at what the
//     plan names, every size fills at what the plan names, and beyond the last that it refuses on either side of one
//     that fills none does.
//   - The steps of a side do not change and change back as a size grows. Two sizes of equal steps answer for every size
//     between them.
//   - No fill pays less at a later moment of the same state. A later moment can only refuse a size, or pay it by other
//     steps, and either begins at an end of a run: neighbouring sizes that fill by equal steps. So both ends of every run
//     answer for it, and where one answers differently every size is asked there.
//
// askRule says where that holds. The sizes asked for their quote are the ends of the last state's runs and the next one
// past the first and the last. Where they are not this state's ends too, or the door and the plan name different
// amounts, every size is asked in the same block (pinned.stands), and in any case every fullEvery. A listing that can't
// stand, as where a later moment refuses the block's top, is asked every size at once. While the head read answers what
// it did, the ends alone are asked anything, and where one of them answers as before, so do the sizes between them
// (Extra.agrees).

// askRule is what a refresh asks of a listing's sizes, and whether a few of them answer for the others.
type askRule struct {
	plan  bool // the front's plan is asked (a listing with a credit mode)
	steps bool // and the pool's steps
	few   bool // the ends of every run answer for the others
	// two is whether two lenders of one pair lend. The pool then can pay a size at the other one from one moment to the
	// next, at the same output, so the steps are asked again there; and it can refuse a size between two of equal steps,
	// so each size keeps its own. With one, only the end of a payback in full moves, by the interest of those seconds, and
	// with it no more than a charge.
	two bool
	// short is whether the sizes asked are the ends of the last state's runs, so that each that fills is one.
	short bool
	// every is whether every size is asked for its quote all the same.
	every bool
}

// ruleOf is a listing's askRule. All sizes are asked where no lender stands behind them, as a quote then costs the node
// little; where a later moment could move a price (a guarded source's hold, a tokenized stock's module); where a safety
// hook's cap is any contract's word; and where a size can be refused inside a run or its steps aren't known: at a lender that
// can't be read or is of a kind not known, a pool that names no steps, or Moolah, which has a least loan and whose loan
// costs more, by the same steps, once a proof of its last payback runs out.
func ruleOf(v DoorView, hooks int, lanes []common.Address, plan *planRead, steps *stepRead) (r askRule) {
	r.plan, r.steps = plan != nil, steps != nil
	r.few = r.plan && r.steps && hooks == 0 && len(lanes) == 0 && !assetModule(v)
	for dir := 0; r.steps && dir < 2; dir++ {
		r.few = r.few && !steps.incomplete[dir] && !slices.ContainsFunc(steps.kinds[dir], leastLoan)
		r.two = r.two || steps.twoLend[dir]
	}
	r.every = printed(v.Scopes)
	return r
}

// asks are the sizes of both directions asked for their quote, their plan and their steps, in that order.
type asks [3][2][]*big.Int

// points are all the sizes: those asked for their plan, or on a listing without a credit mode for their quote.
func (a asks) points() [2][]*big.Int {
	if len(a[1][0])+len(a[1][1]) > 0 {
		return a[1]
	}
	return a[0]
}

// all asks everything of points.
func (r askRule) all(points [2][]*big.Int) (a asks) {
	a[0] = points
	if r.plan {
		a[1] = points
	}
	if r.steps {
		a[2] = points
	}
	return a
}

// asks are what is asked of points at the state's block (first), and at a later moment (later), where ends are the ends
// of their runs.
func (r askRule) asks(points, ends [2][]*big.Int) (first, later asks) {
	first = r.all(points)
	if !r.few {
		return first, first
	}
	later = r.all(ends)
	if !r.every {
		first[0] = withNext(points, ends)
	}
	if r.steps && !r.two {
		first[2], later[2] = ends, [2][]*big.Int{}
	}
	return first, later
}

// withNext are ends and, of points, the next one past each direction's first and last. The last says whether the side's
// lender lends more by now.
func withNext(points, ends [2][]*big.Int) (sizes [2][]*big.Int) {
	for dir, all := range points {
		if len(ends[dir]) == 0 {
			continue
		}
		lo, _ := slices.BinarySearchFunc(all, ends[dir][0], (*big.Int).Cmp)
		hi, _ := slices.BinarySearchFunc(all, ends[dir][len(ends[dir])-1], (*big.Int).Cmp)
		sizes[dir] = slices.Concat(all[max(lo-1, 0):lo], ends[dir], all[hi+1:min(hi+2, len(all))])
	}
	return sizes
}

func (a asks) calls(door common.Address, tokens [2]common.Address, plan *planRead, steps *stepRead) []call {
	return slices.Concat(quoteCalls(door, tokens, a[0]), plan.calls(door, tokens, a[1]), steps.calls(tokens, a[2]))
}

// split is rets, the answers of a's calls, by what they were asked for.
func (a asks) split(rets [][]byte) (parts [3][][]byte) {
	for k, sizes := range a {
		n := len(sizes[0]) + len(sizes[1])
		parts[k], rets = rets[:n], rets[n:]
	}
	return parts
}

// pick is, of rets, the answers of a's calls, those of want's; not ok where a doesn't ask one of them. Each direction's
// sizes are ascending and distinct.
func (a asks) pick(rets [][]byte, want asks) (out [][]byte, ok bool) {
	for k, sizes := range a {
		for dir := range 2 {
			for _, size := range want[k][dir] {
				i, found := slices.BinarySearchFunc(sizes[dir], size, (*big.Int).Cmp)
				if !found || i >= len(rets) {
					return nil, false
				}
				out = append(out, rets[i])
			}
			rets = rets[min(len(rets), len(sizes[dir])):]
		}
	}
	return out, true
}

// lastEnds are, of points, those the last state's ladders say are at the ends of a run, or in a gap between two: within
// 1/256 of them, as a price that moves moves them. A direction with no ladder, or none of its points that near, has all
// of its sizes.
func lastEnds(last *Extra, points [2][]*big.Int) (ends [2][]*big.Int) {
	for dir, l := range last.ladders() {
		if len(l) == 0 {
			ends[dir] = points[dir]
			continue
		}
		spans := [][2]int{{0, 0}, {len(l) - 1, len(l) - 1}}
		for k := 1; k < len(l); k++ {
			if last.Credit.runBegins(dir, k) {
				spans = append(spans, [2]int{k - 1, k})
			}
		}
		for _, size := range points[dir] {
			if slices.ContainsFunc(spans, func(s [2]int) bool {
				lo, hi := l[s[0]][0].ToBig(), l[s[1]][0].ToBig()
				return size.Cmp(lo.Sub(lo, new(big.Int).Rsh(lo, 8))) >= 0 &&
					size.Cmp(hi.Add(hi, new(big.Int).Rsh(hi, 8))) <= 0
			}) {
				ends[dir] = append(ends[dir], size)
			}
		}
		if len(ends[dir]) == 0 {
			ends[dir] = points[dir]
		}
	}
	return ends
}

// gapAt is whether direction dir's ladder quotes nothing between its point k and the one under it.
func (c *Credit) gapAt(dir, k int) bool {
	return c != nil && (k == c.From[dir] || c.StepGaps != nil && slices.Contains(c.StepGaps[dir], k))
}

// runBegins is whether a run of direction dir's ladder begins at its point k.
func (c *Credit) runBegins(dir, k int) bool {
	return c.gapAt(dir, k) || c.gasAt(dir, k) != c.gasAt(dir, k-1)
}

// ends are the sizes at both ends of every run of the state's ladders.
func (e *Extra) ends() (ends [2][]*big.Int) {
	for dir, l := range e.ladders() {
		for k := range l {
			if k == 0 || k == len(l)-1 || e.Credit.runBegins(dir, k) || e.Credit.runBegins(dir, k+1) {
				ends[dir] = append(ends[dir], l[k][0].ToBig())
			}
		}
	}
	return ends
}

// agrees is whether e, read at the ends of last's runs alone, finds last there: the same sizes at the same outputs and
// charges. Where each is paid as it was, too (pinned.payers), all the sizes between them stand.
func (e *Extra) agrees(last *Extra) bool {
	ends := last.ends()
	for dir, l := range e.ladders() {
		if len(l) != len(ends[dir]) {
			return false
		}
		was, k := last.ladders()[dir], 0
		for i, point := range l {
			for was[k][0].Lt(point[0]) && k < len(was)-1 {
				k++
			}
			if !was[k][0].Eq(point[0]) || !was[k][1].Eq(point[1]) || e.Credit.gasAt(dir, i) != last.Credit.gasAt(dir, k) {
				return false
			}
		}
	}
	return true
}

// gasAt is the charge of point k of direction dir's ladder (0: the state names none a point).
func (c *Credit) gasAt(dir, k int) int64 {
	if c == nil || c.StepGas == nil || k >= len(c.StepGas[dir]) {
		return 0
	}
	return c.StepGas[dir][k]
}

// recent is whether every size was asked for its quote within fullEvery of the unix second at.
func (e *Extra) recent(at int64) bool {
	age := at - e.FullAt // under 0 where another clock wrote the state
	return age >= 0 && age < int64(fullEvery/time.Second)
}

// due is whether every size is asked for its quote again at the unix second at, of a listing whose state is e.
func (e *Extra) due(at int64) bool { return !e.Few || !e.recent(at) }

// settled is whether another read of all sizes on e would find nothing that e doesn't hold: each ladder ends where last's,
// the state before it, did, within 1/256, and its gaps are as narrow as gapSizes makes them.
func (e *Extra) settled(last *Extra) bool {
	for dir, l := range e.ladders() {
		was := last.ladders()[dir]
		if len(l) == 0 && len(was) == 0 {
			continue
		}
		if len(l) == 0 || len(was) == 0 || !within(l[len(l)-1][0].ToBig(), was[len(was)-1][0].ToBig(), 8) {
			return false
		}
		for k := 1; k < len(l); k++ {
			if e.Credit.gapAt(dir, k) && !within(l[k-1][0].ToBig(), l[k][0].ToBig(), 7) {
				return false
			}
		}
	}
	return true
}

// within is whether a and b are less than b/2^n apart.
func within(a, b *big.Int, n uint) bool {
	d := new(big.Int).Sub(a, b)
	return d.Abs(d).Cmp(new(big.Int).Rsh(b, n)) <= 0
}

// sumOf names answers, each a call's return data, nil where it reverted.
func sumOf(answers [][]byte) string {
	h := crypto.NewKeccakState()
	for _, ret := range answers {
		_, _ = fmt.Fprintf(h, "%t%d:", ret == nil, len(ret))
		_, _ = h.Write(ret)
	}
	return hexutil.Encode(h.Sum(nil)[:16])
}

// paidBy is how a size that fills is paid: whether the front routes it, and the pool's path and steps.
type paidBy struct {
	routed      bool
	path, count uint8
	step        [2]stepDesc
}

func (p swapStepPlan) paidBy() paidBy {
	return paidBy{routed: true, path: p.poolPath, count: p.stepCount, step: [2]stepDesc{p.step1, p.step2}}
}

// paidBy is how the i-th size of direction dir is paid at the state's block; not ok where it does not fill, or its steps
// can't be read, which keeps it from being quoted.
func (s *pinned) paidBy(dir, i int) (paidBy, bool) {
	switch {
	case i < 0 || i >= len(s.outputs[dir]) || s.outputs[dir][i] == nil:
		return paidBy{}, false
	case i >= len(s.routed[dir]) || !s.routed[dir][i]:
		return paidBy{}, true
	case i >= len(s.stepOK[dir]):
		return paidBy{routed: true}, true
	}
	return s.stepPlans[dir][i].paidBy(), s.stepOK[dir][i]
}

// spread is what each of points pays at the state's block: what the door quoted (quotes) where it was asked, else what
// the front's plan names, but nothing next to a size that the door refused. ok is false where that doesn't stand for
// the door: it names another amount than the plan, or refuses one of two sizes with others between that the plan names,
// or all that it was asked.
func spread(points, asked, quotes, planned [2][]*big.Int) (outputs [2][]*big.Int, ok bool) {
	ok = true
	for dir, sizes := range points {
		outputs[dir] = make([]*big.Int, len(sizes))
		k := 0 // the next one asked
		fills := func(k int) bool { return k < 0 || k >= len(asked[dir]) || quotes[dir][k] != nil }
		for i, size := range sizes {
			plan := planned[dir][i]
			if plan != nil {
				if plan = new(big.Int).SetBit(plan, routedBit, 0); plan.Sign() == 0 {
					plan = nil
				}
			}
			switch {
			case k < len(asked[dir]) && asked[dir][k].Cmp(size) == 0:
				quote := quotes[dir][k]
				outputs[dir][i], k = quote, k+1
				ok = ok && (quote == nil || plan != nil && plan.Cmp(quote) == 0)
			case fills(k-1) && fills(k):
				outputs[dir][i] = plan
			case plan != nil && k > 0 && k < len(asked[dir]):
				ok = false
			}
		}
		if len(asked[dir]) < len(sizes) && !slices.ContainsFunc(quotes[dir], func(q *big.Int) bool { return q != nil }) {
			ok = false
		}
	}
	return outputs, ok
}

// stands is whether the sizes asked for their quote answer for every one of points: the plan stands for the door
// (spread), and both ends of every run were asked.
func (s *pinned) stands(points, asked [2][]*big.Int) bool {
	for dir, ends := range s.ends(points, false) {
		if slices.ContainsFunc(ends, func(end *big.Int) bool {
			_, found := slices.BinarySearchFunc(asked[dir], end, (*big.Int).Cmp)
			return !found
		}) {
			return false
		}
	}
	return s.planStands
}

// payers names how each of ends is paid, of the sizes points: two lenders of a kind can pay the same at the same charge.
func (s *pinned) payers(points, ends [2][]*big.Int) string {
	h := crypto.NewKeccakState()
	for dir, sizes := range points {
		for i, size := range sizes {
			if slices.ContainsFunc(ends[dir], func(end *big.Int) bool { return end.Cmp(size) == 0 }) {
				how, ok := s.paidBy(dir, i)
				_, _ = fmt.Fprintf(h, "%d%t%v;", dir, ok, how)
			}
		}
	}
	return hexutil.Encode(h.Sum(nil)[:16])
}

// ends are, of points, the sizes at both ends of every run at the state's block. A short read holds no size between
// two of them, so there two ends on both sides of a gap can look like the inside of a run: each size is one.
func (s *pinned) ends(points [2][]*big.Int, short bool) (ends [2][]*big.Int) {
	for dir, sizes := range points {
		for i, size := range sizes {
			how, ok := s.paidBy(dir, i)
			below, a := s.paidBy(dir, i-1)
			above, b := s.paidBy(dir, i+1)
			if ok && (short || !a || !b || below != how || above != how) {
				ends[dir] = append(ends[dir], size)
			}
		}
	}
	return ends
}

// readSteps gives every size of points that the front routes and that fills its steps: its own where it was asked for
// them (asked, whose answers rets are), else those of the two around it that were, where they are equal. The others are
// asked in one more read of the same block, by the reads of it (lead) that answered at before.
func (t *PoolTracker) readSteps(ctx context.Context, multicall common.Address, s *pinned, steps *stepRead,
	tokens [2]common.Address, points, asked [2][]*big.Int, rets [][]byte, lead []call, at [][]byte, block *big.Int,
	o override) error {
	type answer struct {
		plan swapStepPlan
		ok   bool
	}
	told := [2]map[string]answer{{}, {}}
	for {
		plans, ok := steps.readStepPlans(&t.stepGas, rets, asked)
		var left [2][]*big.Int
		for dir, sizes := range points {
			for i, size := range asked[dir] {
				told[dir][size.String()] = answer{plans[dir][i], ok[dir][i]}
			}
			s.stepPlans[dir], s.stepOK[dir] = make([]swapStepPlan, len(sizes)), make([]bool, len(sizes))
			var below answer
			var between []int
			top := -1
			for i, size := range sizes {
				own, known := told[dir][size.String()]
				s.stepPlans[dir][i], s.stepOK[dir][i] = own.plan, own.ok
				if s.outputs[dir][i] == nil || !s.routed[dir][i] {
					continue
				}
				top = i
				if !known {
					between = append(between, i)
					continue
				}
				if below.ok && own.ok && below.plan.paidBy() == own.plan.paidBy() {
					for _, k := range between {
						s.stepPlans[dir][k], s.stepOK[dir][k] = own.plan, true
					}
					between = nil
				}
				for _, k := range between {
					left[dir] = append(left[dir], sizes[k])
				}
				below, between = own, nil
			}
			for _, k := range between {
				left[dir] = append(left[dir], sizes[k])
			}
			// the sizes past the last that fills say which lender's read stands ahead of it, where that makes a difference
			if top >= 0 && s.stepPlans[dir][top].poolPath == stepPathOwnSwapRead && steps.readsDiffer(&t.stepGas, dir) {
				for _, size := range sizes[top+1:] {
					if _, known := told[dir][size.String()]; !known {
						left[dir] = append(left[dir], size)
					}
				}
			}
			steps.ownReads(&t.stepGas, dir, sizes, s.stepPlans[dir])
		}
		if asked = left; len(left[0])+len(left[1]) == 0 {
			return nil
		}
		read, batch, err := t.askAll(nil, multicall, lead, 0, len(lead), steps.calls(tokens, asked), block, o)
		if err != nil {
			return err
		}
		if err = t.send(ctx, batch); err != nil {
			return err
		}
		if rets, err = read.answers(batch); err != nil {
			return err
		}
		if !slices.EqualFunc(rets[:len(lead)], at, bytes.Equal) {
			return ErrMisplaced
		}
		rets = rets[len(lead):]
	}
}

// readsDiffer is whether direction dir's lenders are read at different costs (ownReads).
func (sr *stepRead) readsDiffer(g *stepGasTable, dir int) bool {
	return slices.ContainsFunc(sr.kinds[dir], func(kind uint8) bool { return g.ownReadGas(kind) != sr.ownRead[dir] })
}
