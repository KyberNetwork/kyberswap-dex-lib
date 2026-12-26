package algebrav1

import (
	"sort"

	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// SwapCheckpoints quotes amounts of one pool state as the pool's IPoolSim adapter does. The fee is the snapshot's, so a
// swap takes every step of its loop before the one it ends in whole, whatever its amount: the quoter
// walks the loop once per direction, as far as the amounts asked for reach, keeping where a swap
// stands at the top of each loop (swapFrom), and a quote goes on from the last of these that its
// amount reaches.
type SwapCheckpoints struct {
	p     *PoolSimulator
	walks [2]*swapWalk // by zeroToOne
	// limits are getSqrtPriceLimit's results by zeroToOne, worked out on first use (have).
	limits    [2]v3Utils.Uint160
	limitErrs [2]error
	have      [2]bool
}

// swapWalk is a direction's walk. marks[k] is the state at the top of its k-th loop with used taken
// in; an amount x reaches it when it takes each step before whole and has some left after each,
// which is x > used, and every amount reaches the first state, which used 0.
type swapWalk struct {
	limit v3Utils.Uint160
	marks []swapCheckpoint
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

// CalcAmtOutValue is the value of CalcAmtOut(param) (pool.IAmtOutValueQuoter), with no result built.
func (q *SwapCheckpoints) CalcAmtOutValue(param pool.CalcAmtOutParams) (pool.AmtOutValue, error) {
	return q.p.calcAmtOutValue(param, q)
}

// priceLimit is the pool's getSqrtPriceLimit for the direction, which depends on its state only.
func (q *SwapCheckpoints) priceLimit(zeroToOne bool) (v3Utils.Uint160, error) {
	side := 0
	if zeroToOne {
		side = 1
	}
	if !q.have[side] {
		q.limitErrs[side] = q.p.getSqrtPriceLimit(zeroToOne, &q.limits[side])
		q.have[side] = true
	}
	return q.limits[side], q.limitErrs[side]
}

func (q *SwapCheckpoints) swap(zeroToOne bool, amountRequired *v3Utils.Int256, limitSqrtPrice *v3Utils.Uint160) (
	*SwapResult, error) {
	side := 0
	if zeroToOne {
		side = 1
	}
	if amountRequired.Sign() <= 0 {
		return q.p._calculateSwapAndLock(zeroToOne, amountRequired, limitSqrtPrice)
	}
	l := q.walks[side]
	if l == nil {
		st, err := q.p.swapStart(zeroToOne, (*v3Utils.Int256)(walkIn), limitSqrtPrice)
		if err != nil {
			return q.p._calculateSwapAndLock(zeroToOne, amountRequired, limitSqrtPrice)
		}
		l = &swapWalk{limit: *limitSqrtPrice, marks: []swapCheckpoint{{st: st}}}
		q.walks[side] = l
	}
	if l.limit != *limitSqrtPrice {
		return q.p._calculateSwapAndLock(zeroToOne, amountRequired, limitSqrtPrice)
	}
	x := (*uint256.Int)(amountRequired)
	q.p.extend(l, zeroToOne, x)
	// The last mark the amount reaches.
	k := sort.Search(len(l.marks), func(i int) bool {
		return i > 0 && x.Cmp(&l.marks[i].used) <= 0
	}) - 1
	m := &l.marks[k]
	st := m.st
	st.currentLiquidity = m.st.currentLiquidity.Clone()
	st.cache.amountRequired.Sub(amountRequired, (*v3Utils.Int256)(&m.used))
	return q.p.swapFrom(&st, zeroToOne, limitSqrtPrice, nil)
}

// extend walks l on until a mark has used at least x or the walk ends.
func (p *PoolSimulator) extend(l *swapWalk, zeroToOne bool, x *uint256.Int) {
	last := &l.marks[len(l.marks)-1]
	if l.ended || last.used.Cmp(x) >= 0 {
		return
	}
	st := last.st
	st.currentLiquidity = last.st.currentLiquidity.Clone()
	rec := walkRecorder{l: l, loops: st.loops, x: x}
	res, err := p.swapFrom(&st, zeroToOne, &l.limit, &rec)
	if res != nil || err != nil {
		l.ended = true
	}
}

// walkRecorder keeps a walk's marks as swapFrom goes on from the state with loops loops, until one has used at
// least x.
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
	m.st.currentLiquidity = at.currentLiquidity.Clone()
	m.used.Sub(walkIn, (*uint256.Int)(&at.cache.amountRequired))
	r.l.marks = append(r.l.marks, m)
	return m.used.Cmp(r.x) < 0
}
