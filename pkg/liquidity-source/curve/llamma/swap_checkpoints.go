package llamma

import (
	"sort"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// SwapCheckpoints quotes amounts of one pool state as CalcAmountOut does. A swap takes every band before the one
// it ends in whole, whatever its amount, so the quoter walks the bands once per direction, keeping where a
// swap stands at the top of each turn of its loop (swapOutFrom), and a quote goes on from the last of these
// that its amount reaches.
type SwapCheckpoints struct {
	p     *PoolSimulator
	walks [2]*swapWalk // by the index of the token in
}

// swapWalk is a direction's walk. marks[k] is the state at the top of the loop's (k+1)-th turn, with used
// taken in. An amount (times its precision) reaches it when it takes each band before whole, which is
// amount >= reach. Every amount reaches start.
type swapWalk struct {
	start swapOutState
	marks []swapCheckpoint
	// ticks are the walk's ticks; marks[k] has the first n of them.
	ticks []uint256.Int
}

type swapCheckpoint struct {
	st          swapOutState
	used, reach uint256.Int
	n           int
}

// walkIn is more than any pool takes, in units times a precision: a walk swaps it to take every band whole.
var walkIn = new(uint256.Int).Lsh(uint256.NewInt(1), 200)

var _ = pool.RegisterLegacyAmtOutQuoter((*PoolSimulator).newAmtOutQuoter)

func (t *PoolSimulator) newAmtOutQuoter(_, _ string) pool.IAmtOutQuoter {
	return &SwapCheckpoints{p: t}
}

// CalcAmtOut is the pool's IPoolSim adapter's CalcAmtOut.
func (q *SwapCheckpoints) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return pool.CalcAmtOutWithLegacy(param, func(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
		return q.p.calcAmountOut(param, q.swapOut)
	})
}

func (q *SwapCheckpoints) swapOut(inIdx int, inAmount, po, inPrecision, outPrecision *uint256.Int) (*DetailedTrade,
	error) {
	if inAmount.Gt(walkIn) || inIdx < 0 || inIdx > 1 {
		return q.p.calcSwapOut(inIdx, inAmount, po, inPrecision, outPrecision)
	}
	l := q.walks[inIdx]
	if l == nil {
		var err error
		if l, err = q.p.walkOut(inIdx, po, inPrecision, outPrecision); err != nil {
			return nil, err
		}
		q.walks[inIdx] = l
	}
	// The last mark the amount reaches.
	k := sort.Search(len(l.marks), func(i int) bool { return inAmount.Lt(&l.marks[i].reach) }) - 1
	st, left := l.start, new(uint256.Int).Set(inAmount)
	if k >= 0 {
		m := &l.marks[k]
		st = m.st
		st.out.TicksIn = make([]uint256.Int, m.n, m.n+1)
		copy(st.out.TicksIn, l.ticks)
		left.Sub(left, &m.used)
	}
	return q.p.swapOutFrom(&st, inIdx, inAmount, left, po, inPrecision, outPrecision, nil), nil
}

// walkOut swaps walkIn, keeping a mark at the top of each turn of its loop. reach is the least amount
// that takes each band before whole: what was used before a band and the least amount left that takes it.
func (t *PoolSimulator) walkOut(inIdx int, po, inPrecision, outPrecision *uint256.Int) (*swapWalk, error) {
	start, err := t.swapOutStart()
	if err != nil {
		return nil, err
	}
	l := &swapWalk{start: start}
	st := start
	var reach, usedBefore uint256.Int
	t.swapOutFrom(&st, inIdx, walkIn, new(uint256.Int).Set(walkIn), po, inPrecision, outPrecision,
		func(at *swapOutState, left, need *uint256.Int) {
			m := swapCheckpoint{st: *at, n: len(at.out.TicksIn)}
			m.used.Sub(walkIn, left)
			if need != nil {
				var r uint256.Int
				if r.Add(&usedBefore, need); r.Gt(&reach) {
					reach.Set(&r)
				}
			}
			m.reach.Set(&reach)
			m.st.out.TicksIn = nil
			l.marks = append(l.marks, m)
			l.ticks = at.out.TicksIn
			usedBefore = m.used
		})
	return l, nil
}
