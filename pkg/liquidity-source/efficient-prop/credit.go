package efficientprop

import (
	"slices"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"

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
var planOnly = new(uint256.Int).Lsh(big256.U1, planOnlyBit)

// planRead names a listing with a credit mode whose sizes are classed by its front's plan.
type planRead struct {
	front   common.Address
	listing uint32
}

// calls asks the front's plan of every size of both directions, in quoteCalls' order, the door the taker (on which
// the answer does not depend); none where p is nil.
func (p *planRead) calls(door common.Address, tokens [2]common.Address, points [2][]*uint256.Int) []call {
	if p == nil {
		return nil
	}
	var calls []call
	for dir := range points {
		for _, size := range points[dir] {
			calls = append(calls, call{abi: &frontABI, target: p.front, method: "quoteFrom",
				params: []any{tokens[dir], tokens[1-dir], size, p.listing, planOnly, door}})
		}
	}
	return calls
}

// readPlans is the plan calls' answers by direction and size: nil where the call reverted.
func readPlans(rets [][]byte, points [2][]*uint256.Int) (planned [2][]*uint256.Int) {
	k := 0
	for dir := range points {
		planned[dir] = make([]*uint256.Int, len(points[dir]))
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
func classify(outputs, planned [2][]*uint256.Int) (classed [2][]*uint256.Int, routed [2][]bool) {
	for dir := range outputs {
		classed[dir] = make([]*uint256.Int, len(outputs[dir]))
		routed[dir] = make([]bool, len(outputs[dir]))
		for i, out := range outputs[dir] {
			if out == nil || i >= len(planned[dir]) || planned[dir][i] == nil {
				continue
			}
			pl := planned[dir][i]
			switch {
			case bits(pl, routedBit, 1) == 1:
				untagged := *pl
				untagged[3] &^= 1 << 63 // routedBit
				if !untagged.IsZero() {
					classed[dir][i], routed[dir][i] = out, true
				}
			case pl.Eq(out):
				classed[dir][i] = out
			}
		}
	}
	return classed, routed
}

// collectClassedRun is collectRun on sizes classed by the front's plan (routed; nil where they are not, all inside the
// custody): a ladder is custody points, then routed points, and from is the index of its first routed point, the run's
// length where none routes. The first size past a custody point that is no point, or that is routed and pays less than
// that point (its pool's fee), ends the custody's part, and the run goes on at the next routed size that is a point:
// nothing is quoted between the two parts. Past a routed point, a size that is no point or is inside the custody ends
// the run, as any other falling output does.
func collectClassedRun(sizes, outputs []*uint256.Int, ok, routed []bool) (run []Point, from int) {
	from = -1
	ended := false // the custody's part
	for i, size := range sizes {
		pass := i < len(ok) && ok[i] && i < len(outputs) && outputs[i] != nil && !outputs[i].IsZero() &&
			outputs[i].BitLen() <= maxPointBits && !size.IsZero() && size.BitLen() <= maxPointBits
		r := i < len(routed) && routed[i]
		if from >= 0 && (!pass || !r) {
			break
		}
		if !pass || ended && !r {
			ended = len(run) > 0
			continue
		}
		x, y := size.Clone(), outputs[i].Clone()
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

// maxLenders is how many of its pool's lenders a head read asks: a pool of more is read as one whose lenders are not
// known.
const maxLenders = 8

// lenderShut are the bits of a lender's flags that say whether a route may draw on it at all: live (bit 0), fenced (bit
// 1), in bad debt (bit 6). It may where they are lenderOpen, live alone. lenderLends is set where it gives new loans
// (bit 2); where it is not set a route may still repay it.
const (
	lenderShut  uint8 = 1<<0 | 1<<1 | 1<<6
	lenderOpen  uint8 = 1 << 0
	lenderLends uint8 = 1 << 2
)

// lenderVenus and lenderMoolah are the pool's numbers (venueInfo's kind) for a lender of a cToken market (Venus) and
// for a Moolah one (Lista), which gives no loan under a least size: a route that would borrow less reverts after a good
// quote.
const (
	lenderVenus  = 2
	lenderMoolah = 3
)

// routable is what a credit listing's routed sizes are charged (0: they are not quoted), from its pool's own answers in
// the head read (views): venueCount(), then venueInfo() of each of the first maxLenders, each a call's return data, nil
// where it reverted. A lender takes one of the pool's tokens and lends another, and a route draws only on those of its
// pair's two, base and quote, either way round, and on no retired, fenced or bad-debt one (lenderOpen). The front picks
// between several at the fill, so the charge is the least of their kinds' figures. A pool's owner can add one at any
// time, so every refresh asks. 0 where the pair has no such lender or one is Moolah's; where two on one of the pool's
// pair ids give new loans, since the front, which changes lender by the first one's cash, cap and rate and not by its
// loan-to-value room, then refuses a stretch of sizes between two it fills; and where that is not known: an answer
// missing or not its layout to the byte, or more lenders than maxLenders.
func routable(views [][]byte, base, quote uint8) (gas int64) {
	if len(views) == 0 {
		return 0
	}
	_, ok := exactly(&poolABI, "venueCount", views[0])
	var venues uint256.Int // exactly holds views[0] to the one word
	if !ok || !venues.SetBytes(views[0]).IsUint64() || venues.Uint64() > uint64(len(views)-1) {
		return 0
	}
	lends := map[uint8]bool{}
	for _, view := range views[1 : 1+venues.Uint64()] {
		lender, ok := exactly(&poolABI, "venueInfo", view)
		if !ok {
			return 0
		}
		coll, debt, kind, flags := lender[2].(uint8), lender[3].(uint8), lender[4].(uint8), lender[5].(uint8)
		if (coll != base || debt != quote) && (coll != quote || debt != base) || flags&lenderShut != lenderOpen {
			continue
		}
		pairID, giving := lender[1].(uint8), flags&lenderLends != 0
		if kind == lenderMoolah || giving && lends[pairID] {
			return 0
		}
		lends[pairID] = lends[pairID] || giving
		charge := gasRoute
		if kind == lenderVenus {
			charge = gasVenus
		}
		if gas == 0 || charge < gas {
			gas = charge
		}
	}
	return gas
}

// endSizes are the sizes a credit listing's side is asked beside its grid, from its last ladder (run, split at from,
// Credit.From) and its pool's balance of the token it pays. No read says where the part its pool fills from its own
// tokens ends: at the input that pays the balance, or before it where a bucket, a cap or a fee owed bounds it. The
// sizes are 1/256 under the input that pays the balance at the last own point's price, and 1/256 over the one that pays
// it at the first routed point's, which has the route's fee in it. Where the front routes a size under the input the
// balance would pay, the end is between the two points: the sizes are about their middle, which halves the span at each
// refresh, and one is 1/256 over the routed point. One is 1/256 under the last own point, for a price that has moved.
// And for a side that ends where its lender does, one is the ladder's top, which the grid does not ask where the pool
// holds none of the token, one an eighth under it, for an end a fill has brought nearer, and two are short steps past
// it.
func endSizes(run []Point, from int, balance *uint256.Int) []*uint256.Int {
	if len(run) == 0 || from < 0 || from > len(run) || slices.ContainsFunc(run, func(p Point) bool {
		return p[0] == nil || p[1] == nil || p[0].IsZero() || p[1].IsZero()
	}) {
		return nil
	}
	// an amount past 256 bits is held at the largest: the caller drops any size at or past maxPointInput
	add := func(x, y *uint256.Int) *uint256.Int {
		z, overflow := new(uint256.Int).AddOverflow(x, y)
		if overflow {
			z.SetAllOne()
		}
		return z
	}
	less := func(x *uint256.Int, n uint) *uint256.Int {
		z := new(uint256.Int).Rsh(x, n)
		return z.Sub(x, z) // z is a part of x
	}
	more := func(x *uint256.Int, n uint) *uint256.Int { return add(x, new(uint256.Int).Rsh(x, n)) }
	under := func(x *uint256.Int) *uint256.Int { return less(x, 8) }
	over := func(x *uint256.Int) *uint256.Int { return more(x, 8) }
	pays := func(p Point) *uint256.Int {
		x, overflow := new(uint256.Int).MulDivOverflow(balance, p[0], p[1])
		if overflow {
			x.SetAllOne()
		}
		return x
	}
	top := run[len(run)-1][0].Clone()
	sizes := []*uint256.Int{less(top, 3), top, more(top, 4), more(top, 2)}
	if from == 0 {
		return sizes
	}
	own, end := run[from-1][0].Clone(), pays(run[from-1])
	if from < len(run) {
		routed, past := run[from][0].Clone(), pays(run[from])
		if !routed.Gt(end) {
			end.Rsh(end.Add(own, routed), 1) // ladder sizes, under 2^129 together
			past = end
			sizes = append(sizes, over(routed))
		}
		sizes = append(sizes, over(past))
	}
	return append(sizes, under(end), under(own))
}

// gridReserve is the reserve of token out a direction's sampling grid is scaled by (probeSizes): its pool's balance,
// or on a listing with a credit mode (credit) the reserve the last state recorded, so the grid follows the last ladder
// unscaled where it has one: a pool that may borrow the token pays out no amount its balance bounds.
func gridReserve(p entity.Pool, out int, balance *uint256.Int, credit bool) *uint256.Int {
	if credit && len(p.Reserves) == 2 {
		if r, err := uint256.FromDecimal(p.Reserves[out]); err == nil && !r.IsZero() {
			return r
		}
	}
	return balance
}
