package efficientprop

import (
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
)

// A listing with a credit mode (doorView's creditMode, 1 to 3) fills inside its pool's custody where that fills it
// whole, and past it through its pool's own swap, its credit route, which may borrow the token it pays out: the
// door's quote answers the cheap fill in the first case and the pool's own preview in the second, and the two differ
// in gas by several times. The front tells them apart itself: its tip-taking quoteFrom, with PLAN_ONLY in the tip
// word, answers a size its plan routes with the route's planned output tagged ROUTED, and a size it fills inside the
// custody with the custody answer untagged (PropAMMFront.quoteFrom). That is the front's own route decision, the one
// its fill takes in the same state, so every sampled size is classed by it in every block it is sampled in.

const (
	// planOnlyBit is the tip word's bit that asks the front's plan (PLAN_ONLY), and routedBit the answer's tag of a
	// size the plan routes (ROUTED).
	planOnlyBit = 253
	routedBit   = 255

	// creditModeAlways is the highest credit mode (CREDIT_ALWAYS): every fill routes.
	creditModeAlways = 3
)

// planOnly is the tip word of a plan read: PLAN_ONLY at no tip, the door's own tip in an eth_call that sets no gas
// price.
var planOnly = new(big.Int).Lsh(big.NewInt(1), planOnlyBit)

// planRead names a listing with a credit mode whose sizes are classed by its front's plan.
type planRead struct {
	front   common.Address
	listing uint32
}

// calls asks the front's plan of every size of both directions, in quoteCalls' order, the door the taker (on which
// the answer does not depend); none where p is nil.
func (p *planRead) calls(door common.Address, tokens [2]common.Address, points [2][]*big.Int) []call {
	if p == nil {
		return nil
	}
	var calls []call
	for dir := range points {
		for _, size := range points[dir] {
			calls = append(calls, call{abi: &frontABI, target: p.front, method: "quoteFrom",
				params: []any{tokens[dir], tokens[1-dir], size, big.NewInt(int64(p.listing)), planOnly, door}})
		}
	}
	return calls
}

// readPlans is the plan calls' answers by direction and size: nil where the call reverted.
func readPlans(rets [][]byte, points [2][]*big.Int) (planned [2][]*big.Int) {
	k := 0
	for dir := range points {
		planned[dir] = make([]*big.Int, len(points[dir]))
		for i := range points[dir] {
			if k < len(rets) {
				planned[dir][i] = unpackUint(&frontABI, "quoteFrom", rets[k])
			}
			k++
		}
	}
	return planned
}

// classify is each size's class by the front's plan (planned) beside the door's quote (outputs): routed where the plan
// answers a nonzero output tagged ROUTED; inside the custody where it answers untagged the door's own output. Any other
// size is no point (its output nil): the door refused it, the plan refused it (0, or a revert), or the plan answered
// another amount untagged, which no state of the front gives beside the door's quote.
func classify(outputs, planned [2][]*big.Int) (classed [2][]*big.Int, routed [2][]bool) {
	for dir := range outputs {
		classed[dir] = make([]*big.Int, len(outputs[dir]))
		routed[dir] = make([]bool, len(outputs[dir]))
		for i, out := range outputs[dir] {
			if out == nil || i >= len(planned[dir]) || planned[dir][i] == nil {
				continue
			}
			pl := planned[dir][i]
			switch {
			case pl.Bit(routedBit) == 1:
				if new(big.Int).SetBit(pl, routedBit, 0).Sign() > 0 {
					classed[dir][i], routed[dir][i] = out, true
				}
			case pl.Cmp(out) == 0:
				classed[dir][i] = out
			}
		}
	}
	return classed, routed
}

// collectClassedRun is a direction's ladder from its sizes (ascending) and the door's answers: the passing sizes from
// the smallest, up to the first refusal or falling output after it, at most maxLadderPoints. A size under the listing's
// minimum refuses below the run, a size past its depth above it; a refusal inside the run would leave a span the door
// may not fill, so the run ends there. On sizes classed by the front's plan (routed; nil where they are not, all inside
// the custody) a ladder is custody points, then routed points, and from is the index of its first routed point, the run's
// length where none routes. The first size past a custody point that is no point, or that is routed and pays less than
// that point (its pool's fee), ends the custody's part, and the run goes on at the next routed size that is a point:
// nothing is quoted between the two parts. Past a routed point, a size that is no point or is inside the custody ends
// the run, as any other falling output does.
func collectClassedRun(sizes, outputs []*big.Int, ok, routed []bool) (run []Point, from int) {
	from = -1
	ended := false // the custody's part
	for i, size := range sizes {
		pass := i < len(ok) && ok[i] && i < len(outputs) && outputs[i] != nil && outputs[i].Sign() > 0 &&
			outputs[i].BitLen() <= maxPointBits && size.Sign() > 0 && size.BitLen() <= maxPointBits
		r := i < len(routed) && routed[i]
		if from >= 0 && (!pass || !r) {
			break
		}
		if !pass || ended && !r {
			ended = len(run) > 0
			continue
		}
		x, y := uint256.MustFromBig(size), uint256.MustFromBig(outputs[i])
		if len(run) > 0 && (!x.Gt(run[len(run)-1][0]) || y.Lt(run[len(run)-1][1])) {
			if r && from < 0 {
				ended = true
				continue
			}
			break
		}
		if r && from < 0 {
			from = len(run)
		}
		run = append(run, Point{x, y})
		if len(run) == maxLadderPoints {
			break
		}
	}
	if from < 0 {
		from = len(run)
	}
	return run, from
}

// collectStepRun is collectClassedRun extended with per-size execution tiers, the lenders' steps (lent), charges, and
// window step-flip markers from swapSteps.
// Tiers (0: custody, 1: own-coins swap, 2: separately
// priced own-coins swap after a lender read, 3: one step, 4: two steps) must be non-decreasing, but for two steps
// before one: a pool with two lenders of one pair can split a loan between them and give a larger one from the second.
// A routed point whose step plan/count/gas shifted across the window (flipped[i] == true, while staying
// validly fillable in every sampled block) is skipped without terminating the ladder, and marks a step gap
// across it so valid rungs below and above both survive with no chord across the boundary.
// Any genuine refusal, revert, unfillable, or invalid step (!pass && !flipped[i]) once routed ends the run.
// At a tier, step or window boundary, resume when the output catches up.
// A gap (stepGaps) is marked where a size between was left out or its output fell, and where the number of the lender's
// steps changes, whatever the charges on both sides. A change of the operation within one number of steps, as at the
// size of the loan, is none: the front plans the output before the pool picks its step.
// holes is whether the pool may refuse a size between two that it fills. It may where a lender of the side gives no loan
// under a least size (Moolah): just past the pool's own coins, until the loan is large enough, and at a payback that
// would leave less than the least, of a small loan, where the collateral left over does not cover the least, or of any
// loan at a stopped pool. And it may where two lenders of the pair lend, as the first can hold less room than its cash
// and caps say. There a refused size ends its tier, not the run, any other step is a gap, and past a refused size the
// run goes on where a step is another. The steps are compared, not their charges: beside a dearer lender's step several
// of Moolah's share one charge.
func collectStepRun(sizes, outputs []*big.Int, ok, routed, flipped []bool, tiers []uint8, lent [][2]stepDesc,
	gas []int64, holes bool) (
	run []Point, from int, stepGas []int64, runTiers []uint8, stepGaps []int,
) {
	from = -1
	ended := false // current tier ended (waiting for a higher tier)
	gapPending := false
	var curTier uint8
	var last [2]stepDesc
	steps := func(tier uint8) uint8 { return max(tier, 2) - 2 } // the lender's, of a tier
	for i, size := range sizes {
		pass := i < len(ok) && ok[i] && i < len(outputs) && outputs[i] != nil && outputs[i].Sign() > 0 &&
			outputs[i].BitLen() <= maxPointBits && size.Sign() > 0 && size.BitLen() <= maxPointBits &&
			i < len(gas) && gas[i] > 0
		r := i < len(routed) && routed[i]
		if !pass && r && i < len(flipped) && flipped[i] {
			if len(run) > 0 {
				gapPending = true
			}
			continue
		}
		var tier uint8
		if i < len(tiers) {
			tier = tiers[i]
		}
		if from >= 0 && (!pass || !r) {
			if pass || !holes {
				break
			}
			ended, gapPending = true, true
			continue
		}
		if !pass {
			ended = len(run) > 0
			gapPending = ended
			continue
		}
		if len(run) > 0 && tier < curTier && tier < 3 {
			break
		}
		if ended && tier == curTier && (!holes || lent[i] == last) {
			continue
		}
		x, y := uint256.MustFromBig(size), uint256.MustFromBig(outputs[i])
		if len(run) > 0 {
			below := run[len(run)-1]
			if !x.Gt(below[0]) {
				break
			}
			if y.Lt(below[1]) {
				if tier == curTier && lent[i] == last && !gapPending {
					break
				}
				gapPending = true
				ended = tier > curTier
				continue
			}
		}
		if r && from < 0 {
			from = len(run)
		}
		if len(run) > 0 && len(run) != from &&
			(gapPending || steps(tier) != steps(curTier) || holes && lent[i] != last) {
			stepGaps = append(stepGaps, len(run))
		}
		ended = false
		gapPending = false
		curTier = tier
		last = lent[i]
		run = append(run, Point{x, y})
		stepGas = append(stepGas, gas[i])
		runTiers = append(runTiers, tier)
		if len(run) == maxLadderPoints {
			break
		}
	}
	if from < 0 {
		from = len(run)
	}
	return run, from, stepGas, runTiers, stepGaps
}

// maxLenders is how many lenders a pool can have, by its contract.
const maxLenders = 64

// lendersAsked is how many of a pool's lenders a head read asks for: one more than the pool last counted, so that one
// added since is read with the others, or all that it can have. One past the pool's own count reverts at once.
func (t *PoolTracker) lendersAsked(pool common.Address) int {
	if n, ok := t.lenders.Load(pool); ok {
		return min(n.(int)+1, maxLenders)
	}
	return maxLenders
}

// countLenders keeps a pool's count of its lenders, from the head read's answers. The count only grows: a smaller one is
// an older block's.
func (t *PoolTracker) countLenders(pool common.Address, views [][]byte) {
	n, ok := lenderCount(views)
	if had, held := t.lenders.Load(pool); ok && (!held || had.(int) < n) {
		t.lenders.Store(pool, n)
	}
}

// lenderCount is the pool's count of its lenders, the first of views; not ok where it isn't one that a pool can have.
func lenderCount(views [][]byte) (n int, ok bool) {
	if len(views) == 0 {
		return 0, false
	}
	count, ok := exactly(&poolABI, "venueCount", views[0])
	if !ok || count[0].(*big.Int).Cmp(big.NewInt(maxLenders)) > 0 {
		return 0, false
	}
	return int(count[0].(*big.Int).Int64()), true
}

// lenderShut are the bits of a lender's flags that say whether a route may draw on it at all: live (bit 0), fenced (bit
// 1), in bad debt (bit 6). It may where they are lenderOpen, live alone. lenderLends is set where it gives new loans
// (bit 2); where it is not set a route may still repay it.
const (
	lenderFenced uint8 = 1 << 1
	lenderShut   uint8 = 1<<0 | lenderFenced | 1<<6
	lenderOpen   uint8 = 1 << 0
	lenderLends  uint8 = 1 << 2
)

// lenderVenus and lenderMoolah are the pool's numbers (venueInfo's kind) for a lender of a cToken market (Venus) and
// for a Moolah one (Lista), which gives no loan under a least size. A pool that answers swapSteps refuses such a loan in
// its own quote, so its sizes are left out and the others kept (measured on a pool of that build); one that does not
// may quote it and then revert, so there the kind is refused whole (routableLenders).
const (
	lenderVenus  = 2
	lenderMoolah = 3
)

// routable is what a credit listing's routed sizes are charged (0: they are not quoted), from its pool's own answers in
// the head read (views): venueCount(), then venueInfo() of each of the first maxLenders, each a call's return data, nil
// where it reverted. A lender takes one of the pool's tokens and lends another, and a route draws only on those of its
// pair's two, base and quote, either way round, and on no retired, fenced or bad-debt one (lenderOpen). The front picks
// between several at the fill, so the charge is the dearest of their kinds' figures. A pool's owner can add one at any
// time, so every refresh asks. 0 where the pair has no such lender or one is Moolah's (this pool answers no swapSteps,
// which would refuse a loan under that lender's least); where two on one of the pool's pair ids give new loans, since
// the front, which changes lender by the first one's cash, cap and rate and not by its loan-to-value room, then refuses
// a stretch of sizes between two it fills; and where that is not known: an answer missing or not its layout to the
// byte, or more lenders than maxLenders.
func (g *stepGasTable) routable(views [][]byte, base, quote uint8) (gas int64, kinds []uint8, limit int64) {
	return g.routableLenders(views, base, quote, nil, 0)
}

// Loans and repayments use live, unfenced lenders without bad debt.
// Where the pool answers swapSteps (steps) each size names its lender, so a pair may have two that lend (twoLend).
// Keep the original slot numbers. A step can use a known lender even when a
// different slot is unreadable. Flat routes need the complete list.
// limit is the gas limit of a fill (gasLimitOf) with what the lenders add that a step leaves: a swap reads every lender of
// both its pairs that isn't retired ahead of its steps, one fenced off or in bad debt too, as a pair's debt cap counts what
// is owed at each. The figure of the step's lender holds one of them a pair, and which isn't known, so the cheapest is
// taken off where one of the pair's is open. One that can't be read can be of any pair and kind.
// steps are direction dir's, whose token in is the pool's in-th and whose token out its out-th.
func (g *stepGasTable) routableLenders(views [][]byte, in, out uint8, steps *stepRead, dir int) (gas int64,
	kinds []uint8, limit int64) {
	two := steps == nil || steps.caps.two()
	limit = gasLimitOf(nil, two)
	if steps != nil {
		steps.venues[dir] = [maxLenders]stepVenue{}
		steps.incomplete[dir], steps.twoLend[dir], steps.ownRead[dir] = true, false, gasVenusOwnRead
		steps.hookReads[dir] = steps.hooks
	}
	count, ok := lenderCount(views)
	if !ok {
		return 0, nil, limit
	}
	var venues [maxLenders]stepVenue
	var pair [maxLenders]uint8
	var lending [256]uint8
	var pairs [256]struct { // what reading a pair's lenders takes, in all and at the cheapest, and whether one is open
		reads, least int64
		open, second bool
	}
	incomplete, opposite := false, false
	var beside int64
	for id := range count {
		var view []byte
		if id+1 < len(views) {
			view = views[id+1]
		}
		lender, ok := exactly(&poolABI, "venueInfo", view)
		if !ok {
			incomplete, beside = true, beside+readGasLimit(lenderVenus)
			continue
		}
		coll, debt, kind, flags := lender[2].(uint8), lender[3].(uint8), lender[4].(uint8), lender[5].(uint8)
		if flags&lenderOpen == 0 || ((coll != in || debt != out) && (coll != out || debt != in)) {
			continue
		}
		read, own := readGasLimit(kind), &pairs[lender[1].(uint8)]
		if own.second = own.reads > 0; !own.second || read < own.least {
			own.least = read
		}
		own.reads += read
		if flags&lenderShut != lenderOpen {
			continue
		}
		own.open = true
		opposite = opposite || coll == out
		incomplete = incomplete || kind == lenderMoolah && steps == nil
		venues[id] = stepVenue{kind: kind, open: true}
		pair[id] = lender[1].(uint8)
		if flags&lenderLends != 0 {
			lending[pair[id]]++
		}
	}
	kinds = []uint8{}
	ownRead := int64(gasVenusOwnRead)
	unknown := false
	for id, venue := range venues {
		if !venue.open {
			continue
		}
		if steps != nil {
			steps.venues[dir][id] = venue
			steps.twoLend[dir] = steps.twoLend[dir] || lending[pair[id]] > 1
		} else if lending[pair[id]] > 1 {
			incomplete = true
		}
		if !slices.Contains(kinds, venue.kind) {
			kinds = append(kinds, venue.kind)
		}
		ownRead, unknown = min(ownRead, g.ownReadGas(venue.kind)), unknown || !lenderKnown(venue.kind)
		gas = max(gas, g.flatGas(venue.kind))
	}
	second := false
	for _, p := range pairs {
		if beside += p.reads; p.open {
			beside -= p.least
		}
		second = second || p.second
	}
	if second {
		beside += gasLimitSecond
	}
	if !incomplete {
		limit = gasLimitOf(kinds, two)
	}
	limit += beside
	if steps != nil {
		if steps.incomplete[dir] = incomplete; !incomplete {
			steps.hookReads[dir] = steps.hooks && opposite
			if !unknown {
				steps.ownRead[dir] = max(ownRead, g.ownRoute)
			}
		}
	}
	if incomplete && (steps == nil || gas == 0) {
		return 0, nil, limit
	}
	return gas, kinds, limit
}

// endSizes are the sizes a credit listing's side is asked beside its grid, from its last ladder (run, split at from,
// Credit.From) and its pool's balance of the token it pays. No read says where the part its pool fills from its own
// tokens ends: at the input that pays the balance, or before it where a bucket, a cap or a fee owed bounds it. The
// sizes are 1/256 under the input that pays the balance at the last own point's price, and 1/256 over the one that pays
// it at the first routed point's, which has the route's fee in it: they find the end at once after a fill. Where the
// front routes a size under the input the balance would pay, the end is between the two points (gapSizes), and one is
// 1/256 over the routed point. One is 1/256 under the last own point, for a price that has moved. And for a side that
// ends where its lender does, one is the ladder's top, which the grid does not ask where the pool holds none of the
// token, one an eighth under it, for an end a fill has brought nearer, and three are short steps past it, the least of
// them 1/64, so at most that much stays out.
func endSizes(run []Point, from int, balance *big.Int) []*big.Int {
	if len(run) == 0 || from < 0 || from > len(run) || slices.ContainsFunc(run, func(p Point) bool {
		return p[0] == nil || p[1] == nil || p[0].IsZero() || p[1].IsZero()
	}) {
		return nil
	}
	under := func(x *big.Int) *big.Int { return new(big.Int).Sub(x, new(big.Int).Rsh(x, 8)) }
	over := func(x *big.Int) *big.Int { return new(big.Int).Add(x, new(big.Int).Rsh(x, 8)) }
	pays := func(p Point) *big.Int {
		x := new(big.Int).Mul(balance, p[0].ToBig())
		return x.Quo(x, p[1].ToBig())
	}
	top := run[len(run)-1][0].ToBig()
	past := func(by uint) *big.Int { return new(big.Int).Add(top, new(big.Int).Rsh(top, by)) }
	sizes := []*big.Int{new(big.Int).Sub(top, new(big.Int).Rsh(top, 3)), top, past(6), past(4), past(2)}
	if from == 0 {
		return sizes
	}
	own, end := run[from-1][0].ToBig(), pays(run[from-1])
	if from < len(run) {
		routed, first := run[from][0].ToBig(), pays(run[from])
		if routed.Cmp(end) <= 0 {
			end, first = own, routed
		}
		sizes = append(sizes, over(first))
	}
	return append(sizes, under(end), under(own))
}

// gridReserve is the reserve of token out a direction's sampling grid is scaled by (probeSizes): its pool's balance,
// or on a listing with a credit mode (credit) the reserve the last state recorded, so the grid follows the last ladder
// unscaled where it has one: a pool that may borrow the token pays out no amount its balance bounds.
func gridReserve(p entity.Pool, out int, balance *big.Int, credit bool) *big.Int {
	if credit && len(p.Reserves) == 2 {
		if r, ok := new(big.Int).SetString(p.Reserves[out], 10); ok && r.Sign() > 0 {
			return r
		}
	}
	return balance
}
