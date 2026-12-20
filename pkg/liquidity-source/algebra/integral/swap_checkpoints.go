package integral

import (
	"sort"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// SwapCheckpoints quotes amounts of one pool state as the pool's IPoolSim adapter does. The plugin's fee is set before
// a swap's steps, and the same for every amount of a state, so an exact-in swap takes every step of its loop before the
// one it ends in whole, whatever its amount: the quoter walks the loop once per direction and fee, as far as the
// amounts asked for reach, keeping where a swap stands at the top of each loop (calculateSwapFrom), and a quote goes on
// from the last of these its amount reaches.
type SwapCheckpoints struct {
	p     *PoolSimulator
	walks [2]*swapWalk // by zeroToOne
}

// swapWalk is a walk for one direction, fees and price limit. marks[k] is the state at the top of
// its k-th loop with used taken in; an amount x reaches it when it takes each step before whole and
// has some left after each, which is x > used, and every amount reaches the first state.
type swapWalk struct {
	overrideFee, pluginFee uint32
	lastFee                uint16
	limit                  uint256.Int
	c                      swapConsts
	marks                  []swapCheckpoint
	// ended says the walk stopped by itself: no mark comes after the last.
	ended bool
}

type swapCheckpoint struct {
	st   swapState
	used uint256.Int
}

// walkIn is the amount a walk swaps: more than its steps take before it ends at the price limit,
// for any pool, and small enough for the step math.
var walkIn = new(uint256.Int).Lsh(uint256.NewInt(1), 200)

var _ = pool.RegisterLegacyAmtOutQuoter(func(p *PoolSimulator, _, _ string) pool.IAmtOutQuoter {
	return &SwapCheckpoints{p: p}
})

func (q *SwapCheckpoints) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return q.p.calcAmtOut(param, q)
}

func (q *SwapCheckpoints) calculateSwap(overrideFee, pluginFee uint32, lastFee uint16, zeroToOne bool, amountRequired,
	limitSqrtPrice *uint256.Int, o *swapOutcome) error {
	if amountRequired.Sign() <= 0 { // signed: an exact-out swap, or none
		return q.p.calculateSwap(overrideFee, pluginFee, lastFee, zeroToOne, amountRequired, limitSqrtPrice, o)
	}
	side := 0
	if zeroToOne {
		side = 1
	}
	l := q.walks[side]
	if l == nil || l.overrideFee != overrideFee || l.pluginFee != pluginFee || l.lastFee != lastFee ||
		!l.limit.Eq(limitSqrtPrice) {
		st, c, err := q.p.calculateSwapStart(overrideFee, pluginFee, lastFee, zeroToOne, walkIn, limitSqrtPrice)
		if err != nil {
			return q.p.calculateSwap(overrideFee, pluginFee, lastFee, zeroToOne, amountRequired, limitSqrtPrice, o)
		}
		l = &swapWalk{overrideFee: overrideFee, pluginFee: pluginFee, lastFee: lastFee, limit: *limitSqrtPrice,
			c: c, marks: []swapCheckpoint{{st: st}}}
		q.walks[side] = l
	}
	q.p.extend(l, zeroToOne, amountRequired)
	// The last mark the amount reaches.
	k := sort.Search(len(l.marks), func(i int) bool {
		return i > 0 && amountRequired.Cmp(&l.marks[i].used) <= 0
	}) - 1
	m := &l.marks[k]
	st := m.st
	st.amountRequired.Sub(amountRequired, &m.used)
	c := l.c
	if _, err := q.p.calculateSwapFrom(&st, &c, zeroToOne, limitSqrtPrice, o, nil); err != nil {
		return err
	}
	amountRequired.Set(&st.amountRequired)
	return nil
}

// extend walks l on until a mark has used at least x or the walk ends.
func (p *PoolSimulator) extend(l *swapWalk, zeroToOne bool, x *uint256.Int) {
	last := &l.marks[len(l.marks)-1]
	if l.ended || last.used.Cmp(x) >= 0 {
		return
	}
	st := last.st
	var o swapOutcome
	rec := walkRecorder{l: l, loops: last.st.loops, x: x}
	done, err := p.calculateSwapFrom(&st, &l.c, zeroToOne, &l.limit, &o, &rec)
	if done || err != nil {
		l.ended = true
	}
}

// walkRecorder keeps a walk's marks as calculateSwapFrom goes on from the state with loops loops, until one has
// used at least x.
type walkRecorder struct {
	l     *swapWalk
	loops int
	x     *uint256.Int
}

// atTop keeps a mark of at, the state at the top of a loop, and says whether the walk goes on.
func (r *walkRecorder) atTop(at *swapState) bool {
	if at.loops == r.loops { // the state the walk went on from
		return true
	}
	m := swapCheckpoint{st: *at}
	m.used.Sub(walkIn, &at.amountRequired)
	r.l.marks = append(r.l.marks, m)
	return m.used.Cmp(r.x) < 0
}
