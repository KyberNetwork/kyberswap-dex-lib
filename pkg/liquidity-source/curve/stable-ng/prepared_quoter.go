package stableng

import (
	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/shared"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// PreparedQuoter quotes amounts of one direction of one pool state as CalcAmtOut does, with the scaled
// reserves (xp), A and D worked out once instead of once per amount. They depend only on the state and A,
// and once A stops ramping it is FutureA from then on, so a quote's result is CalcAmtOut's, unit for unit.
// While A is ramping, or for another direction, quotes take CalcAmtOut's own path.
type PreparedQuoter struct {
	p        *PoolSimulator
	from, to int
	// prepared is whether prepare ran; ok whether it found what quotes need: xp, a, and D (d) or the error
	// GetDy returns in its place (dErr).
	prepared, ok bool
	n            int
	xp           [shared.MaxTokenCount]uint256.Int
	a, d         *uint256.Int
	dErr         error
}

var _ = pool.RegisterAmtOutQuoter(func(t *PoolSimulator, tokenIn, tokenOut string) pool.IAmtOutQuoter {
	return &PreparedQuoter{p: t, from: t.Info.GetTokenIndex(tokenIn), to: t.Info.GetTokenIndex(tokenOut)}
})

func (q *PreparedQuoter) CalcAmtOut(param pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	t := q.p
	if q.from < 0 || q.to < 0 || t.Info.GetTokenIndex(param.TokenAmountIn.Token) != q.from ||
		t.Info.GetTokenIndex(param.TokenOut) != q.to {
		return t.CalcAmtOut(param)
	}
	if !q.prepared {
		q.prepare()
	}
	if !q.ok {
		return t.CalcAmtOut(param)
	}
	return t.calcAmtOut(param, q.from, q.to, q)
}

// getDy is GetDy(from, to, dx, nil, dy, adminFee) with xp, A and D prepared.
func (q *PreparedQuoter) getDy(dx, dy, adminFee *uint256.Int) error {
	t, i, j := q.p, q.from, q.to
	var buf [shared.MaxTokenCount]uint256.Int
	xp := buf[:q.n]
	copy(xp, q.xp[:q.n])
	// x: uint256 = xp[i] + (dx * rates[i] / PRECISION)
	var x = number.SafeAdd(&xp[i], number.Div(number.SafeMul(dx, &t.Extra.RateMultipliers[i]), Precision))
	if q.dErr != nil {
		return q.dErr
	}
	return t.getDyByX(q.a, i, j, x, xp, q.d, dy, adminFee)
}

// prepare works out what GetDy works out before x for any amount: xp, A, and D, which it takes from the
// pool's cache or solves as GetY would. It leaves ok false while A is ramping, for one direction that is
// not a swap (from == to), and if any of it panics, so that those quotes take CalcAmtOut's path and do
// what it does.
func (q *PreparedQuoter) prepare() {
	q.prepared = true
	t := q.p
	if q.from == q.to || t.Extra.FutureA == nil || t.Extra.FutureATime > t.unixNow() {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			q.ok = false
		}
	}()
	xp := XpMem(t.Extra.RateMultipliers, t.Reserves)
	q.n = copy(q.xp[:], xp)
	q.a = t._A()
	if q.a == nil {
		return
	}
	d, err := t.cachedD(xp)
	if err != nil {
		q.dErr = err
	} else if d != nil {
		q.d = new(uint256.Int).Set(d)
	} else {
		var solved uint256.Int
		if err := t.getD(xp, q.a, &solved); err != nil {
			q.dErr = err
		} else {
			q.d = &solved
		}
	}
	q.ok = true
}
