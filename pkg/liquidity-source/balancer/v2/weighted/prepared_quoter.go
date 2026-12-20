package weighted

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/balancer/v2/math"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// PreparedQuoter quotes amounts of one direct swap of one pool state as CalcAmtOut does, with the work that does
// not depend on the amount done once: the token indexes, the upscaled balances, the out-given-in maximum input and
// the weights' exponent. Every step that depends on the amount runs as in OnSwap and CalcOutGivenIn, in the same
// order, so a quote's result and error are CalcAmtOut's. A paused pool, a swap through a base pool, or a state
// whose balances do not convert takes CalcAmtOut's own path.
type PreparedQuoter struct {
	p                 *PoolSimulator
	tokenIn, tokenOut string
	prepared, ok      bool
	indexIn, indexOut int
	balanceIn         *uint256.Int // upscaled
	balanceOut        *uint256.Int // upscaled
	maxIn, exponent   *uint256.Int
	maxInErr, expErr  error
}

var _ = pool.RegisterAmtOutQuoter(func(s *PoolSimulator, tokenIn, tokenOut string) pool.IAmtOutQuoter {
	return &PreparedQuoter{p: s, tokenIn: tokenIn, tokenOut: tokenOut}
})

func (q *PreparedQuoter) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if params.TokenAmountIn.Token != q.tokenIn || params.TokenOut != q.tokenOut {
		return q.p.CalcAmtOut(params)
	}
	if !q.prepared {
		q.prepare()
	}
	if !q.ok {
		return q.p.CalcAmtOut(params)
	}
	amountOut, err := q.onSwap(&params.TokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}
	return q.p.buildSwapResult(q.tokenOut, amountOut, nil), nil
}

// prepare works out what OnSwap and CalcOutGivenIn work out from the state alone.
func (q *PreparedQuoter) prepare() {
	q.prepared = true
	s := q.p
	if s.paused {
		return
	}
	q.indexIn, q.indexOut = s.GetTokenIndex(q.tokenIn), s.GetTokenIndex(q.tokenOut)
	if q.indexIn < 0 || q.indexOut < 0 {
		return
	}
	balanceIn, overflow := uint256.FromBig(s.Info.Reserves[q.indexIn])
	if overflow {
		return
	}
	balanceOut, overflow := uint256.FromBig(s.Info.Reserves[q.indexOut])
	if overflow {
		return
	}
	var err error
	if q.balanceIn, err = _upscale(s.poolTypeVer, balanceIn, s.scalingFactors[q.indexIn]); err != nil {
		return
	}
	if q.balanceOut, err = _upscale(s.poolTypeVer, balanceOut, s.scalingFactors[q.indexOut]); err != nil {
		return
	}
	q.maxIn, q.maxInErr = math.FixedPoint.MulDown(q.balanceIn, math.MAX_IN_RATIO)
	q.exponent, q.expErr = math.FixedPoint.DivDown(s.normalizedWeights[q.indexIn], s.normalizedWeights[q.indexOut])
	q.ok = true
}

// onSwap is OnSwap from its fee on, with the balances upscaled.
func (q *PreparedQuoter) onSwap(amountIn *uint256.Int) (*uint256.Int, error) {
	s := q.p
	feeAmount, err := math.FixedPoint.MulUp(amountIn, s.swapFeePercentage)
	if err != nil {
		return nil, err
	}

	amountInAfterFee, err := math.FixedPoint.Sub(amountIn, feeAmount)
	if err != nil {
		return nil, err
	}

	if err := s.validateMaxInRatio(q.indexIn, amountIn); err != nil {
		return nil, err
	}

	scaledAmountIn, err := _upscale(s.poolTypeVer, amountInAfterFee, s.scalingFactors[q.indexIn])
	if err != nil {
		return nil, err
	}

	amountOut, err := q.outGivenIn(scaledAmountIn)
	if err != nil {
		return nil, err
	}

	return _downscaleDown(s.poolTypeVer, amountOut, s.scalingFactors[q.indexOut])
}

// outGivenIn is WeightedMath.CalcOutGivenIn (CalcOutGivenInV1 for version 1 pools) of the upscaled balances and
// the direction's weights, with the maximum input and the exponent worked out once.
func (q *PreparedQuoter) outGivenIn(amountIn *uint256.Int) (*uint256.Int, error) {
	if q.maxInErr != nil {
		return nil, q.maxInErr
	}

	if amountIn.Gt(q.maxIn) {
		return nil, math.ErrMaxInRatio
	}

	denominator, err := math.FixedPoint.Add(q.balanceIn, amountIn)
	if err != nil {
		return nil, err
	}

	base, err := math.FixedPoint.DivUp(q.balanceIn, denominator)
	if err != nil {
		return nil, err
	}

	if q.expErr != nil {
		return nil, q.expErr
	}

	var power *uint256.Int
	if q.p.poolTypeVer == poolTypeVer1 {
		power, err = math.FixedPoint.PowUpV1(base, q.exponent)
	} else {
		power, err = math.FixedPoint.PowUp(base, q.exponent)
	}
	if err != nil {
		return nil, err
	}

	return math.FixedPoint.MulDown(q.balanceOut, math.FixedPoint.Complement(power))
}
