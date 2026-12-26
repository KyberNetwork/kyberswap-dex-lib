package balancerv1

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

// PreparedQuoter quotes amounts of one direction of one pool state as CalcAmountOut does, behind the IPoolSim
// adapter, with the work that does not depend on the amount done once: the two records, the maximum input, the
// spot price before the swap, the weight ratio and the fee factors. Every step that depends on the amount runs as
// in swapExactAmountIn, CalcOutGivenIn and CalcSpotPrice, in the same order, and a work-out that failed fails a
// quote where the swap's own step would, so a quote's result and error are the adapter's. An unbound token or a
// pool without public swaps takes the adapter's own path.
type PreparedQuoter struct {
	p                 *PoolSimulator
	tokenIn, tokenOut string
	prepared, ok      bool

	in, out    Record
	totalIn    *uint256.Int
	maxTotalIn *uint256.Int

	maxIn           *uint256.Int // balance in × MAX_IN_RATIO
	spotPriceBefore *uint256.Int
	weightRatio     *uint256.Int // CalcOutGivenIn's
	oneMinusFee     *uint256.Int // CalcOutGivenIn's adjustedIn factor and CalcSpotPrice's BONE - swapFee
	scale           *uint256.Int // CalcSpotPrice's BONE / (BONE - swapFee)

	maxInErr, spotErr, weightErr, feeErr, scaleErr error
}

var _ = pool.RegisterLegacyAmtOutQuoter(func(s *PoolSimulator, tokenIn, tokenOut string) pool.IAmtOutQuoter {
	return &PreparedQuoter{p: s, tokenIn: tokenIn, tokenOut: tokenOut}
})

func (q *PreparedQuoter) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	if params.TokenAmountIn.Token != q.tokenIn || params.TokenOut != q.tokenOut || params.Limit != nil {
		return pool.AsIPoolSim(q.p).CalcAmtOut(params)
	}
	if !q.prepared {
		q.prepare()
	}
	if !q.ok {
		return pool.AsIPoolSim(q.p).CalcAmtOut(params)
	}
	amountOut, err := q.swapExactAmountIn(&params.TokenAmountIn.Amount)
	if err != nil {
		return nil, err
	}
	return &pool.CalcAmtOutResult{
		TokenAmountOut: &pool.TokenAmt{Token: q.tokenOut, Amount: *amountOut},
		Gas:            q.p.gas.SwapExactAmountIn,
	}, nil
}

// prepare works out what swapExactAmountIn works out from the state alone.
func (q *PreparedQuoter) prepare() {
	q.prepared = true
	s := q.p
	q.in, q.out = s.records[q.tokenIn], s.records[q.tokenOut]
	if !q.in.Bound || !q.out.Bound || !s.publicSwap {
		return
	}
	q.totalIn, q.maxTotalIn = s.totalAmountsIn[q.tokenIn], s.maxTotalAmountsIn[q.tokenIn]
	q.maxIn, q.maxInErr = BNum.BMul(q.in.Balance, BConst.MAX_IN_RATIO)
	q.spotPriceBefore, q.spotErr = BMath.CalcSpotPrice(q.in.Balance, q.in.Denorm, q.out.Balance, q.out.Denorm,
		s.swapFee)
	q.weightRatio, q.weightErr = BNum.BDiv(q.in.Denorm, q.out.Denorm)
	q.oneMinusFee, q.feeErr = BNum.BSub(BConst.BONE, s.swapFee)
	if q.feeErr == nil {
		q.scale, q.scaleErr = BNum.BDiv(BConst.BONE, q.oneMinusFee)
	}
	q.ok = true
}

// swapExactAmountIn is swapExactAmountIn of the direction, after its bound and public-swap checks.
func (q *PreparedQuoter) swapExactAmountIn(tokenAmountIn *uint256.Int) (*uint256.Int, error) {
	// validateAmountIn
	if q.maxInErr != nil {
		return nil, q.maxInErr
	}
	if tokenAmountIn.Gt(q.maxIn) {
		return nil, ErrMaxInRatio
	}
	bAddTotalAmountInAndAmountIn, err := BNum.BAdd(q.totalIn, tokenAmountIn)
	if err != nil {
		return nil, err
	}
	if bAddTotalAmountInAndAmountIn.Gt(q.maxTotalIn) {
		return nil, ErrMaxTotalInRatio
	}

	if q.spotErr != nil {
		return nil, q.spotErr
	}

	tokenAmountOut, err := q.calcOutGivenIn(tokenAmountIn)
	if err != nil {
		return nil, err
	}

	balanceIn, err := BNum.BAdd(q.in.Balance, tokenAmountIn)
	if err != nil {
		return nil, err
	}

	balanceOut, err := BNum.BSub(q.out.Balance, tokenAmountOut)
	if err != nil {
		return nil, err
	}

	spotPriceAfter, err := q.spotPrice(balanceIn, balanceOut)
	if err != nil {
		return nil, err
	}

	if spotPriceAfter.Lt(q.spotPriceBefore) {
		return nil, ErrMathApprox
	}

	bDivTokenAmountInAndOut, err := BNum.BDiv(tokenAmountIn, tokenAmountOut)
	if err != nil {
		return nil, err
	}

	if q.spotPriceBefore.Gt(bDivTokenAmountInAndOut) {
		return nil, ErrMathApprox
	}

	return tokenAmountOut, nil
}

// calcOutGivenIn is BMath.CalcOutGivenIn of the direction's records and the pool's fee.
func (q *PreparedQuoter) calcOutGivenIn(tokenAmountIn *uint256.Int) (*uint256.Int, error) {
	if q.weightErr != nil {
		return nil, q.weightErr
	}
	if q.feeErr != nil {
		return nil, q.feeErr
	}

	adjustedIn, err := BNum.BMul(tokenAmountIn, q.oneMinusFee)
	if err != nil {
		return nil, err
	}

	bAddTokenBalanceInAndAdjustedIn, err := BNum.BAdd(q.in.Balance, adjustedIn)
	if err != nil {
		return nil, err
	}

	y, err := BNum.BDiv(q.in.Balance, bAddTokenBalanceInAndAdjustedIn)
	if err != nil {
		return nil, err
	}

	foo, err := BNum.BPow(y, q.weightRatio)
	if err != nil {
		return nil, err
	}

	bar, err := BNum.BSub(BConst.BONE, foo)
	if err != nil {
		return nil, err
	}

	return BNum.BMul(q.out.Balance, bar)
}

// spotPrice is BMath.CalcSpotPrice of balances and the direction's weights, at the pool's fee.
func (q *PreparedQuoter) spotPrice(balanceIn, balanceOut *uint256.Int) (*uint256.Int, error) {
	numer, err := BNum.BDiv(balanceIn, q.in.Denorm)
	if err != nil {
		return nil, err
	}

	denom, err := BNum.BDiv(balanceOut, q.out.Denorm)
	if err != nil {
		return nil, err
	}

	ratio, err := BNum.BDiv(numer, denom)
	if err != nil {
		return nil, err
	}

	if q.feeErr != nil {
		return nil, q.feeErr
	}
	if q.scaleErr != nil {
		return nil, q.scaleErr
	}

	return BNum.BMul(ratio, q.scale)
}
