package liquiditybookv20

import (
	"math/big"
	"sort"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// OutQuoter quotes amounts of one pool state as CalcAmountOut does. A swap takes every bin before
// the one it ends in whole, whatever its amount, so the quoter walks the bins once per direction,
// keeping where a swap stands at the top of each bin's loop (swapOutFrom), and a quote goes on from
// the last of these that its amount reaches.
type OutQuoter struct {
	p      *PoolSimulator
	ladder [2]*outLadder // by swapForY
}

// outLadder is a direction's walk. marks[k] is the state at the top of the loop at its k-th bin with
// used taken in. An amount x reaches it when it takes every bin before whole and has some left at
// each of them: x above used at every mark up to k, which is x > reach. Every amount reaches the
// first state, which used 0. (A bin's whole amount with its fee is above 0 but for a fee above
// 100%, which a pool's parameters would have to allow; reach keeps such a walk exact all the same.)
type outLadder struct {
	marks []outMark
	// changes are the walk's bin changes; marks[k] has the first n of them.
	changes []binReserveChanges
}

type outMark struct {
	st          swapOutState
	used, reach *big.Int
	n           int
}

// walkIn is more than any pool takes: a walk swaps it to take every bin whole.
var walkIn = new(big.Int).Lsh(big.NewInt(1), 2048)

var _ = pool.RegisterLegacyOutQuoter((*PoolSimulator).newOutQuoter)

func (p *PoolSimulator) newOutQuoter(_, _ string) pool.IOutQuoter {
	return &OutQuoter{p: p}
}

// CalcAmtOut is the pool's IPoolSim adapter's CalcAmtOut.
func (q *OutQuoter) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return pool.CalcAmtOutWithLegacy(param, func(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
		return q.p.calcAmountOut(param, q.getSwapOut)
	})
}

func (q *OutQuoter) getSwapOut(amountIn *big.Int, swapForY bool) (*getSwapOutResult, error) {
	if err := q.p.checkSwapInLimit(amountIn, swapForY); err != nil {
		return nil, err
	}
	side := 0
	if swapForY {
		side = 1
	}
	l := q.ladder[side]
	if l == nil {
		l = q.p.walkOut(swapForY)
		q.ladder[side] = l
	}
	// The last mark the amount reaches.
	k := sort.Search(len(l.marks), func(i int) bool {
		return i > 0 && amountIn.Cmp(l.marks[i].reach) <= 0
	}) - 1
	m := &l.marks[k]
	st := m.st
	st.amountOut, st.swapFee = new(big.Int).Set(m.st.amountOut), new(big.Int).Set(m.st.swapFee)
	if m.n > 0 {
		st.binsReserveChanges = make([]binReserveChanges, m.n, m.n+1)
		for i, c := range l.changes[:m.n] {
			st.binsReserveChanges[i] = binReserveChanges{BinID: c.BinID,
				AmountXIn: new(big.Int).Set(c.AmountXIn), AmountXOut: new(big.Int).Set(c.AmountXOut),
				AmountYIn: new(big.Int).Set(c.AmountYIn), AmountYOut: new(big.Int).Set(c.AmountYOut)}
		}
	}
	return q.p.swapOutFrom(&st, new(big.Int).Sub(amountIn, m.used), swapForY, nil)
}

// walkOut walks a swap of more than the pool takes, keeping a mark at the top of each bin's loop.
func (p *PoolSimulator) walkOut(swapForY bool) *outLadder {
	l := &outLadder{}
	st := p.swapOutStart()
	l.marks = append(l.marks, outMark{st: st, used: new(big.Int), reach: new(big.Int)})
	st.amountOut, st.swapFee = new(big.Int), new(big.Int) // the first mark keeps its own
	_, _ = p.swapOutFrom(&st, new(big.Int).Set(walkIn), swapForY, func(at *swapOutState, left *big.Int) bool {
		m := outMark{st: *at, n: len(at.binsReserveChanges), used: new(big.Int).Sub(walkIn, left)}
		m.reach = m.used
		if prev := l.marks[len(l.marks)-1].reach; prev.Cmp(m.reach) > 0 {
			m.reach = prev
		}
		m.st.amountOut, m.st.swapFee = new(big.Int).Set(at.amountOut), new(big.Int).Set(at.swapFee)
		m.st.binsReserveChanges = nil
		l.marks = append(l.marks, m)
		l.changes = at.binsReserveChanges
		return true
	})
	return l
}
