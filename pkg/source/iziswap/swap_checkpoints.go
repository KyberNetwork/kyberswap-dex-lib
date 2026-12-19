package iziswap

import (
	"sort"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/iziswap/swap"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// SwapCheckpoints quotes amounts of one pool state as CalcAmountOut does. A swap takes each turn of its loop
// (a limit order and a range of points) whole, but for the turn it ends in, whatever its amount; the quoter
// swaps more than the pool takes once per direction, keeping the loop's state after each whole turn, and a
// quote goes on from the last of these that its amount reaches.
type SwapCheckpoints struct {
	p     *PoolSimulator
	walks [2]*swapWalk // by x2y
}

// swapWalk is a direction's walk. marks[k] is the loop's state after its k-th turn, with used taken in.
// An amount x reaches marks[k] when it takes each turn up to k whole: x >= reach, the least amount that
// takes turn k whole from marks[k-1], made monotone over k. Every amount reaches the start.
type swapWalk struct {
	start *swap.SwapLoop
	marks []swapCheckpoint
}

type swapCheckpoint struct {
	s           *swap.SwapLoop
	used, reach uint256.Int
}

// walkIn is the most a swap takes (amounts are uint128): a walk swaps it to take every turn whole.
var walkIn = new(uint256.Int).Rsh(new(uint256.Int).SetAllOne(), 128)

// maxTurnSlack is how far past a turn's own amount the walk looks for the least amount that takes it whole.
const maxTurnSlack = 16

var _ = pool.RegisterLegacyAmtOutQuoter((*PoolSimulator).newAmtOutQuoter)

func (p *PoolSimulator) newAmtOutQuoter(_, _ string) pool.IAmtOutQuoter {
	return &SwapCheckpoints{p: p}
}

// CalcAmtOut is the pool's IPoolSim adapter's CalcAmtOut.
func (q *SwapCheckpoints) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	return pool.CalcAmtOutWithLegacy(param, func(param pool.CalcAmountOutParams) (*pool.CalcAmountOutResult, error) {
		return q.p.calcAmountOut(param, q.swapAmountIn)
	})
}

func (q *SwapCheckpoints) swapAmountIn(amount *uint256.Int, limitPt int, x2y bool) (swap.SwapResult, error) {
	if amount.Sign() <= 0 || amount.Gt(walkIn) {
		return q.p.swapAmountIn(amount, limitPt, x2y)
	}
	side := 0
	if x2y {
		side = 1
	}
	l := q.walks[side]
	if l == nil {
		l = q.p.walkOut(limitPt, x2y)
		q.walks[side] = l
	}
	// The last mark the amount reaches.
	k := sort.Search(len(l.marks), func(i int) bool { return amount.Lt(&l.marks[i].reach) }) - 1
	var s *swap.SwapLoop
	if k < 0 {
		s = l.start.Clone()
		s.Amount = amount
	} else {
		m := &l.marks[k]
		s = m.s.Clone()
		s.Amount = new(uint256.Int).Sub(amount, &m.used)
	}
	return s.Run(), nil
}

// walkOut swaps walkIn, keeping a mark after each whole turn of the loop. A turn's reach is the least amount
// left that takes it to the same state, which is at most a little more than what the turn takes (its fee is
// rounded); the walk ends where it finds none.
func (p *PoolSimulator) walkOut(limitPt int, x2y bool) *swapWalk {
	l := &swapWalk{start: swap.NewSwapLoop(new(uint256.Int), limitPt, p.PoolInfo, x2y)}
	s := l.start.Clone()
	s.Amount = new(uint256.Int).Set(walkIn)
	var used, reach uint256.Int
	for !s.Done() {
		before := s.Clone()
		s.Step()
		if s.Finished() {
			break
		}
		var took, left uint256.Int
		took.Sub(before.Amount, s.Amount)
		need, ok := leastWhole(before, s, &took)
		if !ok {
			break
		}
		used.Add(&used, &took)
		left.Sub(&used, &took)
		if left.Add(&left, need); left.Gt(&reach) {
			reach.Set(&left)
		}
		l.marks = append(l.marks, swapCheckpoint{s: s.Clone(), used: used, reach: reach})
	}
	return l
}

// leastWhole is the least amount left at before that takes its turn to after's state, after having taken took.
func leastWhole(before, after *swap.SwapLoop, took *uint256.Int) (*uint256.Int, bool) {
	for d := uint64(0); d <= maxTurnSlack; d++ {
		try := new(uint256.Int).AddUint64(took, d)
		t := before.Clone()
		t.Amount.Set(try)
		t.Step()
		if !t.Finished() && t.SameAs(after) && new(uint256.Int).Sub(try, t.Amount).Eq(took) {
			return try, true
		}
	}
	return nil, false
}
