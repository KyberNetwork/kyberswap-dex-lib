package base

import (
	"time"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// PreparedQuoter quotes amounts of one pool state as CalcAmtOut does, with D of the reserves solved once
// instead of once per amount. D depends only on the reserves and A, so a quote's result is CalcAmtOut's,
// unit for unit. While A is ramping it changes with time, so quotes then solve for D as CalcAmtOut does.
type PreparedQuoter struct {
	p *PoolSimulator
	// D was solved (done): d is it, err why solving failed, or panicked that solving panicked.
	done, panicked bool
	d              *uint256.Int
	err            error
}

var _ = pool.RegisterAmtOutQuoter(func(t *PoolSimulator, _, _ string) pool.IAmtOutQuoter {
	return &PreparedQuoter{p: t}
})

func (q *PreparedQuoter) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	t := q.p
	// GetDy solves for D for two coins of the pool, after the reserves scaled and A without error; for
	// anything else, and while A ramps, CalcAmtOut's own path. Once A stops ramping, A is FutureA from
	// then on, so the D solved here is the one GetDy would solve.
	from, to := t.GetTokenIndex(param.TokenAmountIn.Token), t.GetTokenIndex(param.TokenOut)
	if from < 0 || to < 0 || t.FutureA == nil || t.FutureATime > time.Now().Unix() {
		return t.calcAmtOut(param, nil)
	}
	if !q.done {
		q.solve()
	}
	switch {
	case q.panicked:
		return t.calcAmtOut(param, nil) // it panics where it would
	case q.err != nil:
		return nil, q.err
	case q.d == nil: // the reserves did not scale: GetDy fails before D
		return t.calcAmtOut(param, nil)
	}
	return t.calcAmtOut(param, q.d)
}

func (q *PreparedQuoter) solve() {
	q.done, q.panicked = true, true
	if xp, err := q.p.xp(); err == nil {
		q.d, q.err = q.p.getDU256(xp, q.p.FutureA)
	}
	q.panicked = false
}
