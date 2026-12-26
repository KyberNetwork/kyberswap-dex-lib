package liquiditybookv21

import (
	"sort"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// SwapCheckpoints quotes amounts of one pool state as the pool's IPoolSim adapter does. A swap takes every bin before
// the one it ends in whole, whatever its amount, so the quoter walks the bins once per direction,
// keeping where a swap stands at the top of each bin's loop (swapOutFrom), and a quote goes on from
// the last of these that its amount reaches.
type SwapCheckpoints struct {
	p     *PoolSimulator
	walks [2]*swapWalk // by swapForY
}

// swapWalk is a direction's walk. marks[k] is the state at the top of the loop at its k-th bin with
// used taken in. An amount x reaches it when it takes every bin before whole and has some left at
// each of them: x above used at every mark up to k, which is x > reach. Every amount reaches the
// first state, which used 0. (A bin's whole amount with its fee is above 0 but for a fee above
// 100%, which a pool's parameters would have to allow; reach keeps such a walk exact all the same.)
type swapWalk struct {
	marks []swapCheckpoint
	// changes are the walk's bin changes; marks[k] has the first n of them.
	changes []binReserveChanges
}

type swapCheckpoint struct {
	st          swapOutState
	used, reach uint256.Int
	n           int
}

var _ = pool.RegisterLegacyAmtOutQuoter(func(p *PoolSimulator, _, _ string) pool.IAmtOutQuoter {
	return &SwapCheckpoints{p: p}
})

func (q *SwapCheckpoints) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return q.p.calcAmtOut(param, q.getSwapOut)
}

// getSwapOut is the pool's getSwapOutU256, going on from the walk's last mark that the amount reaches.
func (q *SwapCheckpoints) getSwapOut(amountsInLeft *uint256.Int, swapForY bool) (*swapResult, error) {
	side := 0
	if swapForY {
		side = 1
	}
	l := q.walks[side]
	if l == nil {
		l = q.p.walkOut(swapForY)
		q.walks[side] = l
	}
	// The last mark the amount reaches.
	k := sort.Search(len(l.marks), func(i int) bool {
		return i > 0 && amountsInLeft.Cmp(&l.marks[i].reach) <= 0
	}) - 1
	m := &l.marks[k]
	st := m.st
	if m.n > 0 {
		st.binsReserveChanges = append(make([]binReserveChanges, 0, m.n+1), l.changes[:m.n]...)
	}
	amountsInLeft.Sub(amountsInLeft, &m.used)
	return q.p.swapOutFrom(&st, amountsInLeft, swapForY, nil)
}

// walkOut walks a swap of as much as the pool takes, keeping a mark at the top of each bin's loop.
func (p *PoolSimulator) walkOut(swapForY bool) *swapWalk {
	l := &swapWalk{}
	st := p.swapOutStart()
	l.marks = append(l.marks, swapCheckpoint{st: st})
	var max uint256.Int
	max.SetAllOne()
	left := max
	_, _ = p.swapOutFrom(&st, &left, swapForY, func(at *swapOutState, left *uint256.Int) bool {
		m := swapCheckpoint{st: *at, n: len(at.binsReserveChanges)}
		m.st.binsReserveChanges = nil
		m.used.Sub(&max, left)
		m.reach = m.used
		if prev := &l.marks[len(l.marks)-1].reach; prev.Cmp(&m.reach) > 0 {
			m.reach = *prev
		}
		l.marks = append(l.marks, m)
		l.changes = at.binsReserveChanges
		return true
	})
	return l
}
