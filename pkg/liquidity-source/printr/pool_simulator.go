package printr

import (
	"github.com/goccy/go-json"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

type PoolSimulator struct {
	pool.Sim

	// Immutable curve parameters (from StaticExtra)
	printrAddr     string
	basePair       string
	totalCurves    uint16
	maxTokenSupply *uint256.Int
	virtualReserve *uint256.Int

	// Mutable state (from Extra)
	reserve             *uint256.Int
	completionThreshold *uint256.Int
	tradingFee          uint16
	paused              bool
	graduated           bool
}

var _ = pool.RegisterFactory0(DexType, NewPoolSimulator)

func NewPoolSimulator(ep entity.Pool) (*PoolSimulator, error) {
	var extra Extra
	if err := json.Unmarshal([]byte(ep.Extra), &extra); err != nil {
		return nil, err
	}

	var staticExtra StaticExtra
	if err := json.Unmarshal([]byte(ep.StaticExtra), &staticExtra); err != nil {
		return nil, err
	}

	maxTokenSupply, err := uint256.FromDecimal(staticExtra.MaxTokenSupply)
	if err != nil {
		return nil, err
	}

	virtualReserve, err := uint256.FromDecimal(staticExtra.VirtualReserve)
	if err != nil {
		return nil, err
	}

	sim, err := pool.SimFromEntity(ep)
	if err != nil {
		return nil, err
	}

	return &PoolSimulator{
		Sim:                 sim,
		printrAddr:          staticExtra.PrintrAddr,
		basePair:            staticExtra.BasePair,
		totalCurves:         staticExtra.TotalCurves,
		maxTokenSupply:      maxTokenSupply,
		virtualReserve:      virtualReserve,
		reserve:             extra.Reserve,
		completionThreshold: extra.CompletionThreshold,
		tradingFee:          extra.TradingFee,
		paused:              extra.Paused,
		graduated:           extra.Graduated,
	}, nil
}

func (s *PoolSimulator) CalcAmtOut(params pool.CalcAmtOutParams) (*pool.CalcAmtOutResult, error) {
	tokenAmountIn, tokenOut := params.TokenAmountIn, params.TokenOut

	indexIn, indexOut := s.GetTokenIndex(tokenAmountIn.Token), s.GetTokenIndex(tokenOut)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	if s.paused {
		return nil, ErrContractPaused
	}
	if s.graduated || (s.completionThreshold != nil && s.completionThreshold.IsZero()) {
		return nil, ErrTokenGraduated
	}

	amountIn := &tokenAmountIn.Amount
	if amountIn.IsZero() {
		return nil, ErrZeroAmount
	}

	isSell := indexIn == 1

	var (
		amountOut    *uint256.Int
		reserveDelta *uint256.Int
		remainingIn  *uint256.Int
		gas          int64
	)

	if !isSell {
		// Buy: user spends basePair, receives tokens
		// First calculate how many tokens the baseSpend yields
		tokenAmount := CalcBuyTokenAmount(
			s.maxTokenSupply, s.totalCurves,
			s.virtualReserve, s.reserve,
			s.tradingFee, amountIn,
		)

		if tokenAmount.IsZero() {
			return nil, ErrZeroAmount
		}

		// Then get the exact cost for that token amount (for fee accounting)
		result := CalcBuyCost(
			s.maxTokenSupply, s.totalCurves,
			s.virtualReserve, s.reserve,
			s.completionThreshold, s.tradingFee,
			tokenAmount,
		)

		amountOut = result.AvailableAmount
		// Solidity: reserve += cost - fee (curveCost only, not fee portion)
		reserveDelta = new(uint256.Int).Sub(result.Cost, result.Fee) // Cost = curveCost + Fee
		// Remaining = baseSpend - actualCost
		if amountIn.Gt(result.Cost) {
			remainingIn = new(uint256.Int).Sub(amountIn, result.Cost) // amountIn > Cost
		}
		gas = buyGas
	} else {
		// Sell: user spends tokens, receives basePair
		result := CalcSellRefund(
			s.maxTokenSupply, s.totalCurves,
			s.virtualReserve, s.reserve,
			s.tradingFee, amountIn,
		)

		if result.Refund.IsZero() {
			return nil, ErrZeroAmount
		}

		amountOut = result.Refund
		// Solidity: reserve -= (refund + fee) = curveRefund
		reserveDelta = new(uint256.Int).Add(result.Refund, result.Fee)
		// Remaining = input - actualTokensSold (if capped by issuedSupply)
		if amountIn.Gt(result.TokenAmountIn) {
			remainingIn = new(uint256.Int).Sub(amountIn, result.TokenAmountIn) // amountIn > TokenAmountIn
		}
		gas = sellGas
	}

	var remainingTokenAmountIn *pool.TokenAmt
	if remainingIn != nil && !remainingIn.IsZero() {
		remainingTokenAmountIn = &pool.TokenAmt{
			Token:  tokenAmountIn.Token,
			Amount: *remainingIn,
		}
	}

	return &pool.CalcAmtOutResult{
		TokenAmountOut:         &pool.TokenAmt{Token: tokenOut, Amount: *amountOut},
		RemainingTokenAmountIn: remainingTokenAmountIn,
		Gas:                    gas,
		SwapInfo: &SwapInfo{
			IsSell:        isSell,
			reserveDelta:  reserveDelta,
			PrintrAddress: s.printrAddr,
		},
	}, nil
}

func (s *PoolSimulator) CalcAmtIn(params pool.CalcAmtInParams) (*pool.CalcAmtInResult, error) {
	tokenAmountOut, tokenIn := params.TokenAmountOut, params.TokenIn

	indexIn, indexOut := s.GetTokenIndex(tokenIn), s.GetTokenIndex(tokenAmountOut.Token)
	if indexIn < 0 || indexOut < 0 {
		return nil, ErrInvalidToken
	}

	if s.paused {
		return nil, ErrContractPaused
	}
	if s.graduated || (s.completionThreshold != nil && s.completionThreshold.IsZero()) {
		return nil, ErrTokenGraduated
	}

	amountOut := &tokenAmountOut.Amount
	if amountOut.IsZero() {
		return nil, ErrZeroAmount
	}

	isSell := indexIn == 1

	var (
		amountIn     *uint256.Int
		reserveDelta *uint256.Int
		remainingOut *pool.TokenAmt
		gas          int64
	)

	if !isSell {
		// Buy exact tokens: calculate cost directly
		result := CalcBuyCost(
			s.maxTokenSupply, s.totalCurves,
			s.virtualReserve, s.reserve,
			s.completionThreshold, s.tradingFee,
			amountOut,
		)
		if result.AvailableAmount.IsZero() {
			return nil, ErrInsufficientReserves
		}
		if amountOut.Gt(result.AvailableAmount) { // capped by completionThreshold
			remainingOut = &pool.TokenAmt{Token: tokenAmountOut.Token}
			remainingOut.Amount.Sub(amountOut, result.AvailableAmount)
		}

		amountIn = result.Cost
		reserveDelta = new(uint256.Int).Sub(result.Cost, result.Fee) // Cost = curveCost + Fee
		gas = buyGas
	} else {
		// Sell for exact base output: binary search for the token amount.
		amountIn, _, reserveDelta = calcSellAmountIn(
			s.maxTokenSupply, s.totalCurves,
			s.virtualReserve, s.reserve,
			s.tradingFee, amountOut,
		)

		if amountIn == nil {
			return nil, ErrInsufficientReserves
		}

		gas = sellGas
	}

	return &pool.CalcAmtInResult{
		TokenAmountIn:           &pool.TokenAmt{Token: tokenIn, Amount: *amountIn},
		RemainingTokenAmountOut: remainingOut,
		Gas:                     gas,
		SwapInfo: &SwapInfo{
			IsSell:        isSell,
			reserveDelta:  reserveDelta,
			PrintrAddress: s.printrAddr,
		},
	}, nil
}

// calcSellAmountIn binary searches for the token amount that yields at least targetRefund.
func calcSellAmountIn(
	maxTokenSupply *uint256.Int,
	totalCurves uint16,
	virtualReserve *uint256.Int,
	reserve *uint256.Int,
	tradingFee uint16,
	targetRefund *uint256.Int,
) (*uint256.Int, *uint256.Int, *uint256.Int) {
	if totalCurves == 0 {
		return nil, nil, nil
	}

	// Upper bound: all issued supply
	initialTokenReserve := new(uint256.Int).Div(maxTokenSupply, uint256.NewInt(uint64(totalCurves)))
	curveConstant := new(uint256.Int).Mul(virtualReserve, initialTokenReserve)
	vPlusR := new(uint256.Int).Add(virtualReserve, reserve)
	if vPlusR.IsZero() {
		return nil, nil, nil
	}
	tokenReserve := new(uint256.Int).Div(curveConstant, vPlusR)
	issuedSupply := new(uint256.Int).Sub(initialTokenReserve, tokenReserve) // tokenReserve <= initialTokenReserve

	if issuedSupply.IsZero() {
		return nil, nil, nil
	}

	var low, high, mid, bestAmount, bestFee, bestDelta uint256.Int
	high.Set(issuedSupply)

	for i := 0; i < 100 && !low.Gt(&high); i++ {
		mid.Add(&low, &high).Div(&mid, uint256.NewInt(2))

		result := CalcSellRefund(
			maxTokenSupply, totalCurves,
			virtualReserve, reserve,
			tradingFee, &mid,
		)

		if result.Refund.Lt(targetRefund) {
			low.AddUint64(&mid, 1)
		} else {
			bestAmount.Set(result.TokenAmountIn)
			bestFee.Set(result.Fee)
			bestDelta.Add(result.Refund, result.Fee)
			high.SubUint64(&mid, 1)
		}
	}

	if bestAmount.IsZero() {
		return nil, nil, nil
	}

	return new(uint256.Int).Set(&bestAmount), new(uint256.Int).Set(&bestFee), new(uint256.Int).Set(&bestDelta)
}

func (s *PoolSimulator) UpdateState(params pool.UpdateStateParams) {
	swapInfo, ok := params.SwapInfo.(*SwapInfo)
	if !ok {
		return
	}

	if swapInfo.IsSell {
		// Sell: reserve -= (refund + fee)
		s.reserve.Sub(s.reserve, swapInfo.reserveDelta) // a sell refunds at most reserve (curve invariant)
	} else {
		// Buy: reserve += curveCost (cost minus fee)
		s.reserve.Add(s.reserve, swapInfo.reserveDelta)
	}
}

func (s *PoolSimulator) CloneState() pool.IPoolSim {
	cloned := *s
	cloned.reserve = new(uint256.Int).Set(s.reserve)
	cloned.completionThreshold = new(uint256.Int).Set(s.completionThreshold)
	return &cloned
}

func (s *PoolSimulator) GetMetaInfo(_, _ string) any {
	return MetaInfo{
		BlockNumber: s.Info.BlockNumber,
	}
}
