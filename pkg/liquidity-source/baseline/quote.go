package baseline

import (
	"github.com/holiman/uint256"

	big256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

func (p *PoolSimulator) quoteAmountOut(isBuy bool, amountIn *uint256.Int) (*quoteResult, error) {
	if err := p.checkState(); err != nil {
		return nil, err
	}

	state := cloneQuoteState(p.extra.QuoteState)
	if isBuy {
		return quoteBuyExactIn(state, amountIn)
	}
	return quoteSellExactIn(state, amountIn)
}

func (p *PoolSimulator) quoteAmountIn(isBuy bool, amountOut *uint256.Int) (*quoteResult, error) {
	if err := p.checkState(); err != nil {
		return nil, err
	}

	state := cloneQuoteState(p.extra.QuoteState)
	if isBuy {
		return quoteBuyExactOut(state, amountOut)
	}
	return quoteSellExactOut(state, amountOut)
}

// checkState bounds the state to what the signed math relies on: values below 2^255, a swap fee
// of at most 50% and token decimals that fit 10^n.
func (p *PoolSimulator) checkState() error {
	s := p.extra.QuoteState
	if s == nil || s.SnapshotCurveParams.BLV == nil {
		return ErrNoRate
	}
	c := s.SnapshotCurveParams
	for _, x := range []*uint256.Int{c.BLV, c.Circ, c.Supply, c.SwapFee, c.Reserves, c.TotalSupply, c.ConvexityExp,
		c.LastInvariant, s.QuoteBlockBuyDeltaCirc, s.QuoteBlockSellDeltaCirc, s.TotalSupply, s.TotalBTokens,
		s.TotalReserves, s.LiquidityFeePct, s.PendingSurplus, s.MaxSellDelta} {
		if val(x).Sign() < 0 {
			return errInvalidCurveState
		}
	}
	if val(c.SwapFee).Gt(halfWad) || s.ReserveDecimals > 77 {
		return errInvalidCurveState
	}
	return nil
}

func quoteBuyExactIn(state *QuoteState, reservesIn *uint256.Int) (*quoteResult, error) {
	if reservesIn.IsZero() {
		return nil, ErrInvalidAmountIn
	}

	tokensOut, _, accountingFee, reserveDelta, err := solveBuy(state, reservesIn)
	if err != nil {
		return nil, err
	}
	if tokensOut.Sign() <= 0 {
		return nil, ErrNoRate
	}

	next := cloneQuoteState(state)
	applyQuoteState(next, &tokensOut, &reserveDelta, &accountingFee)

	return &quoteResult{
		AmountOut:     floor0(&tokensOut),
		Fee:           floor0(&accountingFee),
		AccountingFee: floor0(&accountingFee),
		ReserveDelta:  &reserveDelta,
		State:         next,
	}, nil
}

func quoteSellExactIn(state *QuoteState, tokensIn *uint256.Int) (*quoteResult, error) {
	if tokensIn.IsZero() {
		return nil, ErrInvalidAmountIn
	}
	if tokensIn.Sign() < 0 { // above 2^255, so above any sell capacity
		return nil, errTradeExceedsLimit
	}

	var deltaCirc uint256.Int
	deltaCirc.Neg(tokensIn)
	reserveDelta, fee, err := quoteSwap(state, &deltaCirc)
	if err != nil {
		return nil, err
	}
	if reserveDelta.Sign() <= 0 {
		return nil, ErrNoRate
	}

	next := cloneQuoteState(state)
	applyQuoteState(next, &deltaCirc, &reserveDelta, &fee)

	return &quoteResult{
		AmountOut:     floor0(&reserveDelta),
		Fee:           floor0(&fee),
		AccountingFee: floor0(&fee),
		ReserveDelta:  &reserveDelta,
		State:         next,
	}, nil
}

func quoteBuyExactOut(state *QuoteState, tokensOut *uint256.Int) (*quoteResult, error) {
	if tokensOut.IsZero() {
		return nil, ErrInvalidAmountOut
	}
	if tokensOut.Sign() < 0 { // above 2^255, so above any supply
		return nil, errTradeExceedsLimit
	}

	cost, fee, err := quoteBuyExactOutCost(state, tokensOut)
	if err != nil {
		return nil, err
	}
	if cost.Sign() <= 0 {
		return nil, ErrNoRate
	}

	var reserveDelta uint256.Int
	reserveDelta.Neg(&cost)
	next := cloneQuoteState(state)
	applyQuoteState(next, tokensOut, &reserveDelta, &fee)

	return &quoteResult{
		AmountOut:     floor0(&cost),
		Fee:           floor0(&fee),
		AccountingFee: floor0(&fee),
		ReserveDelta:  &reserveDelta,
		State:         next,
	}, nil
}

func quoteSellExactOut(state *QuoteState, reservesOut *uint256.Int) (*quoteResult, error) {
	if reservesOut.IsZero() {
		return nil, ErrInvalidAmountOut
	}

	tokensIn, publicFee, err := solveSellExactOut(state, reservesOut)
	if err != nil {
		return nil, err
	}
	if tokensIn.Sign() <= 0 {
		return nil, ErrNoRate
	}

	accountingQuote, err := quoteSellExactIn(cloneQuoteState(state), &tokensIn)
	if err != nil {
		return nil, err
	}

	next := cloneQuoteState(state)
	var deltaCirc uint256.Int
	deltaCirc.Neg(&tokensIn)
	applyQuoteState(next, &deltaCirc, accountingQuote.ReserveDelta, accountingQuote.AccountingFee)

	return &quoteResult{
		AmountOut:     floor0(&tokensIn),
		Fee:           floor0(&publicFee),
		AccountingFee: cloneU(accountingQuote.AccountingFee),
		ReserveDelta:  accountingQuote.ReserveDelta,
		State:         next,
	}, nil
}

// clampGuess bounds a binary search's first upper bound to [2, maxDelta].
func clampGuess(guess, maxDelta *uint256.Int, overflow bool) uint256.Int {
	hi := *guess
	if hi.LtUint64(2) {
		hi.SetUint64(2)
	}
	if overflow || hi.Gt(maxDelta) {
		hi.Set(maxDelta)
	}
	return hi
}

func solveBuy(state *QuoteState, target *uint256.Int) (delta, fee, accountingFee, reserveDelta uint256.Int,
	err error) {
	p := state.SnapshotCurveParams
	price, err := computeActivePrice(p)
	if err != nil {
		return delta, fee, accountingFee, reserveDelta, err
	}

	var ovf bool
	var feeFactor uint256.Int
	feeFactor.Add(wad, feeFactor.Lsh(val(p.SwapFee), 1))
	priceWithFee := mulWad(&price, &feeFactor, &ovf)
	if ovf || priceWithFee.IsZero() {
		return delta, fee, accountingFee, reserveDelta, errInvalidCurveState
	}

	// an estimate too large for 256 bits is above maxDelta anyway
	normalized := normalizeWad(target, state.ReserveDecimals, &ovf)
	estimatedDeltaWad := divWad(&normalized, &priceWithFee, &ovf)
	estimatedDeltaWad = add(&estimatedDeltaWad, &estimatedDeltaWad, &ovf)
	estimatedDelta := denormalizeWad(&estimatedDeltaWad, bTokenDecimals, &ovf)
	var maxDelta uint256.Int
	maxDelta.MulDivOverflow(val(state.TotalBTokens), big256.U99, big256.U100)
	if maxDelta.IsZero() {
		return delta, fee, accountingFee, reserveDelta, errSolverFailed
	}

	hi := clampGuess(&estimatedDelta, &maxDelta, ovf)
	for hi.Lt(&maxDelta) {
		cost, _, quoteErr := quoteBuyExactOutCost(state, &hi)
		if quoteErr == nil && !cost.Gt(target) {
			hi.Lsh(&hi, 1)
			if hi.Gt(&maxDelta) {
				hi.Set(&maxDelta)
			}
			continue
		}
		break
	}

	var lo, mid, gap uint256.Int
	lo.SetOne()
	delta.SetOne()
	// lo < hi <= maxDelta throughout, so neither the gap nor the midpoint sum wraps
	for hi.Gt(&lo) && gap.Sub(&hi, &lo).GtUint64(1) {
		mid.Rsh(mid.Add(&lo, &hi), 1)
		cost, _, quoteErr := quoteBuyExactOutCost(state, &mid)
		if quoteErr == nil && !cost.Gt(target) {
			lo.Set(&mid)
			delta.Set(&mid)
		} else {
			hi.Set(&mid)
		}
	}

	cost, quoteFee, err := quoteBuyExactOutCost(state, &delta)
	if err != nil {
		return delta, fee, accountingFee, reserveDelta, err
	}
	if cost.IsZero() || cost.Gt(target) {
		return delta, fee, accountingFee, reserveDelta, errSolverFailed
	}
	fee.Add(&quoteFee, fee.Sub(target, &cost)) // cost <= target
	reserveDelta.Neg(&cost)
	return delta, fee, quoteFee, reserveDelta, nil
}

func quoteBuyExactOutCost(state *QuoteState, tokensOut *uint256.Int) (cost, fee uint256.Int, err error) {
	reserveDelta, fee, err := quoteSwap(state, tokensOut)
	if err != nil {
		return cost, fee, err
	}
	cost.Abs(&reserveDelta)
	return cost, fee, nil
}

func solveSellExactOut(state *QuoteState, targetReservesOut *uint256.Int) (tokensIn, fee uint256.Int, err error) {
	p := state.SnapshotCurveParams
	price, err := computeActivePrice(p)
	if err != nil {
		return tokensIn, fee, err
	}

	var ovf bool
	var feeFactor uint256.Int
	feeFactor.Sub(wad, feeFactor.Lsh(val(p.SwapFee), 1)) // checkState: 2*fee <= wad
	priceWithFee := mulWad(&price, &feeFactor, &ovf)
	if ovf || priceWithFee.IsZero() {
		return tokensIn, fee, errInvalidCurveState
	}

	normalized := normalizeWad(targetReservesOut, state.ReserveDecimals, &ovf)
	estimatedDeltaWad := divWad(&normalized, &priceWithFee, &ovf)
	estimatedDeltaWad = add(&estimatedDeltaWad, &estimatedDeltaWad, &ovf)
	estimatedDelta := denormalizeWadUp(&estimatedDeltaWad, bTokenDecimals, &ovf)
	var liveMaxDelta uint256.Int
	if _, underflow := liveMaxDelta.SubOverflow(val(state.TotalSupply), val(state.TotalBTokens)); underflow {
		return tokensIn, fee, errSolverFailed
	}
	liveMaxDelta.MulDivOverflow(&liveMaxDelta, big256.U99, big256.U100)
	maxDelta := *val(state.MaxSellDelta)
	if liveMaxDelta.Lt(&maxDelta) {
		maxDelta = liveMaxDelta
	}
	if maxDelta.IsZero() {
		return tokensIn, fee, errSolverFailed
	}

	hi := clampGuess(&estimatedDelta, &maxDelta, ovf)
	for hi.Lt(&maxDelta) {
		output := quoteSellOutput(state, &hi)
		if output.Lt(targetReservesOut) {
			hi.Lsh(&hi, 1)
			if hi.Gt(&maxDelta) {
				hi.Set(&maxDelta)
			}
			continue
		}
		break
	}

	if quoteSellOutput(state, &hi).Lt(targetReservesOut) {
		return tokensIn, fee, errSolverFailed
	}

	var lo, gap uint256.Int
	lo.SetOne()
	// lo < hi <= maxDelta throughout, so neither the gap nor the midpoint sum wraps
	for hi.Gt(&lo) && gap.Sub(&hi, &lo).GtUint64(1) {
		var mid uint256.Int
		mid.Rsh(mid.Add(&lo, &hi), 1)
		if !quoteSellOutput(state, &mid).Lt(targetReservesOut) {
			hi = mid
		} else {
			lo = mid
		}
	}

	finalQuote, err := quoteSellExactIn(cloneQuoteState(state), &hi)
	if err != nil {
		return tokensIn, fee, err
	}
	if finalQuote.AmountOut.Lt(targetReservesOut) {
		return tokensIn, fee, errSolverFailed
	}
	fee.Add(finalQuote.Fee, fee.Sub(finalQuote.AmountOut, targetReservesOut)) // checked above
	return hi, fee, nil
}

func quoteSellOutput(state *QuoteState, deltaCirc *uint256.Int) *uint256.Int {
	quote, err := quoteSellExactIn(cloneQuoteState(state), deltaCirc)
	if err != nil {
		return new(uint256.Int)
	}
	return quote.AmountOut
}

// quoteSwap takes a signed circulating delta and returns signed native reserve delta and fees.
func quoteSwap(state *QuoteState, deltaCircNative *uint256.Int) (deltaUserReserves, fees uint256.Int, err error) {
	var absDelta, lower, upper uint256.Int
	absDelta.Abs(deltaCircNative)
	if deltaCircNative.Sign() < 0 && absDelta.Gt(maxSellDelta(state)) {
		return deltaUserReserves, fees, errTradeExceedsLimit
	}

	var ovf bool
	if deltaCircNative.Sign() > 0 {
		lower.Set(val(state.QuoteBlockBuyDeltaCirc))
		upper = add(&lower, deltaCircNative, &ovf)
	} else {
		lower.Neg(val(state.QuoteBlockSellDeltaCirc))
		upper = add(val(state.QuoteBlockSellDeltaCirc), &absDelta, &ovf)
		upper.Neg(&upper)
	}
	if ovf {
		return deltaUserReserves, fees, errTradeExceedsLimit
	}

	beforeUser, beforeInv, err := quoteCumulativeFromSnapshot(state, &lower)
	if err != nil {
		return deltaUserReserves, fees, err
	}
	afterUser, afterInv, err := quoteCumulativeFromSnapshot(state, &upper)
	if err != nil {
		return deltaUserReserves, fees, err
	}

	var deltaUserWad, deltaInvariantWad uint256.Int
	deltaUserWad.Sub(&afterUser, &beforeUser)    // signed
	deltaInvariantWad.Sub(&afterInv, &beforeInv) // signed
	if deltaUserWad.Sgt(&deltaInvariantWad) {
		deltaUserWad = deltaInvariantWad
	}

	if deltaUserWad.Sign() < 0 {
		var absUser, absInv uint256.Int
		userPay := denormalizeWadUp(absUser.Abs(&deltaUserWad), state.ReserveDecimals, &ovf)
		curveNeed := denormalizeWadUp(absInv.Abs(&deltaInvariantWad), state.ReserveDecimals, &ovf)
		deltaUserReserves.Neg(&userPay)
		fees.Sub(&userPay, &curveNeed) // signed
	} else {
		userReceive := denormalizeWad(&deltaUserWad, state.ReserveDecimals, &ovf)
		curveRelease := denormalizeWad(&deltaInvariantWad, state.ReserveDecimals, &ovf)
		deltaUserReserves = userReceive
		fees.Sub(&curveRelease, &userReceive) // signed
	}
	if ovf {
		return deltaUserReserves, fees, errInvalidCurveState
	}
	return deltaUserReserves, fees, nil
}

func quoteCumulativeFromSnapshot(state *QuoteState, cumulativeDeltaCircNative *uint256.Int) (
	userDeltaWad, invariantDeltaWad uint256.Int, err error) {
	if cumulativeDeltaCircNative.IsZero() {
		return userDeltaWad, invariantDeltaWad, nil
	}
	var ovf bool
	deltaCircWad := toWadSigned(cumulativeDeltaCircNative, bTokenDecimals, &ovf)
	if ovf {
		return userDeltaWad, invariantDeltaWad, errTradeExceedsLimit
	}
	userDeltaWad, _, invariantDeltaWad, err = computeSwap(state.SnapshotCurveParams, &deltaCircWad)
	return userDeltaWad, invariantDeltaWad, err
}

// computeSwap returns signed user, fee and invariant deltas for a signed circulating delta.
func computeSwap(params CurveParams, deltaCirc *uint256.Int) (userDelta, fee, invariantDelta uint256.Int, err error) {
	circ := val(params.Circ)
	if circ.IsZero() {
		return computeZeroCircSwap(params, deltaCirc)
	}

	var c1, x1 uint256.Int
	c1.Add(circ, deltaCirc) // signed
	if c1.Sign() < 0 {
		return userDelta, fee, invariantDelta, errTradeExceedsLimit
	}
	var ovf bool
	if c1.IsZero() {
		var feeFactor uint256.Int
		feeFactor.Sub(wad, feeFactor.Lsh(val(params.SwapFee), 1)) // checkState: 2*fee <= wad
		blvValue := mulWad(val(params.BLV), circ, &ovf)
		userDelta = mulWad(&blvValue, &feeFactor, &ovf)
		fee.Sub(val(params.Reserves), &userDelta) // signed
		if ovf {
			return userDelta, fee, invariantDelta, errInvalidCurveState
		}
		return userDelta, fee, *val(params.Reserves), nil
	}

	x1.Sub(val(params.Supply), deltaCirc) // signed
	if x1.Sign() <= 0 {
		return userDelta, fee, invariantDelta, errTradeExceedsLimit
	}

	var newBuffer uint256.Int
	if !x1.Lt(&c1) {
		ratio := divWad(&x1, &c1, &ovf)
		if err := checkPowLimit(&ratio, val(params.ConvexityExp)); err != nil {
			return userDelta, fee, invariantDelta, err
		}
		ratioPowN, err := powWad(&ratio, val(params.ConvexityExp))
		if err != nil {
			return userDelta, fee, invariantDelta, err
		}
		newBuffer = mulDivUp(val(params.LastInvariant), wad, &ratioPowN, &ovf)
	} else {
		var invRatio uint256.Int
		if deltaCirc.Sign() < 0 {
			invRatio = divWad(&c1, &x1, &ovf)
		} else {
			invRatio = divWadUp(&c1, &x1, &ovf)
		}
		if err := checkPowLimit(&invRatio, val(params.ConvexityExp)); err != nil {
			return userDelta, fee, invariantDelta, err
		}
		invRatioPowN, err := powWad(&invRatio, val(params.ConvexityExp))
		if err != nil {
			return userDelta, fee, invariantDelta, err
		}
		newBuffer = mulDivUp(val(params.LastInvariant), &invRatioPowN, wad, &ovf)
	}

	priceBefore, err := computeActivePrice(params)
	if err != nil {
		return userDelta, fee, invariantDelta, err
	}
	priceAfterDenominator := mulWad(&x1, &c1, &ovf)
	if priceAfterDenominator.IsZero() {
		return userDelta, fee, invariantDelta, errInvalidCurveState
	}
	convexSupply := mulWad(val(params.ConvexityExp), val(params.TotalSupply), &ovf)
	premium := mulDiv(&newBuffer, &convexSupply, &priceAfterDenominator, &ovf)
	priceAfter := add(val(params.BLV), &premium, &ovf)
	if priceAfter.Eq(&priceBefore) {
		return userDelta, fee, invariantDelta, errPriceMustChange
	}

	floorValue := mulWadUp(val(params.BLV), &c1, &ovf)
	newReserves := add(&newBuffer, &floorValue, &ovf)
	invariantDelta.Sub(val(params.Reserves), &newReserves) // signed
	fee = computeFee(params, deltaCirc, &newBuffer, &invariantDelta, &ovf)
	userDelta.Sub(&invariantDelta, &fee) // signed
	if ovf {
		return userDelta, fee, invariantDelta, errInvalidCurveState
	}
	return userDelta, fee, invariantDelta, nil
}

func computeZeroCircSwap(params CurveParams, deltaCirc *uint256.Int) (userDelta, fee, invariantDelta uint256.Int,
	err error) {
	if deltaCirc.Sign() <= 0 {
		return userDelta, fee, invariantDelta, errTradeExceedsLimit
	}

	var x1 uint256.Int
	x1.Sub(val(params.Supply), deltaCirc) // signed
	if x1.Sign() <= 0 {
		return userDelta, fee, invariantDelta, errTradeExceedsLimit
	}

	var ovf bool
	var newBuffer uint256.Int
	if !deltaCirc.Lt(&x1) {
		ratio := divWadUp(deltaCirc, &x1, &ovf)
		if err := checkPowLimit(&ratio, val(params.ConvexityExp)); err != nil {
			return userDelta, fee, invariantDelta, err
		}
		ratioPowN, err := powWad(&ratio, val(params.ConvexityExp))
		if err != nil {
			return userDelta, fee, invariantDelta, err
		}
		newBuffer = mulDivUp(val(params.LastInvariant), &ratioPowN, wad, &ovf)
	} else {
		invRatio := divWad(&x1, deltaCirc, &ovf)
		if err := checkPowLimit(&invRatio, val(params.ConvexityExp)); err != nil {
			return userDelta, fee, invariantDelta, err
		}
		invRatioPowN, err := powWad(&invRatio, val(params.ConvexityExp))
		if err != nil {
			return userDelta, fee, invariantDelta, err
		}
		newBuffer = mulDivUp(val(params.LastInvariant), wad, &invRatioPowN, &ovf)
	}

	floorValue := mulWadUp(val(params.BLV), deltaCirc, &ovf)
	newReserves := add(&newBuffer, &floorValue, &ovf)
	invariantDelta.Sub(val(params.Reserves), &newReserves) // signed
	bufferReservesDenominator := mulWad(deltaCirc, &x1, &ovf)
	if bufferReservesDenominator.IsZero() {
		return userDelta, fee, invariantDelta, errInvalidCurveState
	}
	convexSupply := mulWadUp(val(params.ConvexityExp), val(params.TotalSupply), &ovf)
	bufferReserves := mulDivUp(&newBuffer, &convexSupply, &bufferReservesDenominator, &ovf)
	var feeFactor uint256.Int
	feeFactor.Add(wad, feeFactor.Lsh(val(params.SwapFee), 1))
	unitPrice := mulWadUp(val(params.BLV), &feeFactor, &ovf)
	unitPrice = add(&unitPrice, &bufferReserves, &ovf)
	payment := mulWadUp(deltaCirc, &unitPrice, &ovf)
	userDelta.Neg(&payment)
	fee.Add(&invariantDelta, &payment) // signed
	if ovf {
		return userDelta, fee, invariantDelta, errInvalidCurveState
	}
	return userDelta, fee, invariantDelta, nil
}

func computeFee(params CurveParams, deltaCirc, newBuffer, invariantDelta *uint256.Int, ovf *bool) (fee uint256.Int) {
	var absDelta, c1, x1, feeFactor uint256.Int
	absDelta.Abs(deltaCirc)
	c1.Add(val(params.Circ), deltaCirc)   // signed, computeSwap: > 0
	x1.Sub(val(params.Supply), deltaCirc) // signed, computeSwap: > 0

	if deltaCirc.Sign() > 0 {
		convexSupply := mulWadUp(val(params.ConvexityExp), val(params.TotalSupply), ovf)
		denominator := mulWad(&c1, &x1, ovf)
		marginalPremium := mulDivUp(newBuffer, &convexSupply, &denominator, ovf)
		feeFactor.Add(wad, feeFactor.Lsh(val(params.SwapFee), 1))
		unitPrice := mulWadUp(val(params.BLV), &feeFactor, ovf)
		unitPrice = add(&unitPrice, &marginalPremium, ovf)
		marginalCost := mulWadUp(&absDelta, &unitPrice, ovf)
		var absInvariant uint256.Int
		if marginalCost.Gt(absInvariant.Abs(invariantDelta)) {
			fee.Sub(&marginalCost, &absInvariant) // checked above
		}
		return fee
	}

	convexSupply := mulWad(val(params.ConvexityExp), val(params.TotalSupply), ovf)
	denominator := mulWadUp(&c1, &x1, ovf)
	marginalPremium := mulDiv(newBuffer, &convexSupply, &denominator, ovf)
	feeFactor.Sub(wad, feeFactor.Lsh(val(params.SwapFee), 1)) // checkState: 2*fee <= wad
	unitPrice := mulWad(&marginalPremium, &feeFactor, ovf)
	unitPrice = add(val(params.BLV), &unitPrice, ovf)
	marginalReceipt := mulWad(&absDelta, &unitPrice, ovf)
	if invariantDelta.Sgt(&marginalReceipt) {
		fee.Sub(invariantDelta, &marginalReceipt) // checked above
	}
	return fee
}

func computeActivePrice(params CurveParams) (price uint256.Int, err error) {
	circ := val(params.Circ)
	if circ.IsZero() {
		return *val(params.BLV), nil
	}
	var ovf bool
	var buffer uint256.Int
	floorValue := mulWad(val(params.BLV), circ, &ovf)
	if _, underflow := buffer.SubOverflow(val(params.Reserves), &floorValue); underflow {
		return price, errInvalidCurveState
	}
	premiumDenominator := mulWad(val(params.Supply), circ, &ovf)
	if premiumDenominator.IsZero() {
		return price, errInvalidCurveState
	}
	convexSupply := mulWad(val(params.ConvexityExp), val(params.TotalSupply), &ovf)
	premium := mulDiv(&buffer, &convexSupply, &premiumDenominator, &ovf)
	price = add(val(params.BLV), &premium, &ovf)
	if ovf {
		return price, errInvalidCurveState
	}
	return price, nil
}

func maxSellDelta(state *QuoteState) *uint256.Int {
	return val(state.MaxSellDelta)
}

// applyQuoteState takes signed deltas; stored state fields never go below zero.
func applyQuoteState(state *QuoteState, deltaCirc, reserveDelta, fee *uint256.Int) {
	if state == nil {
		return
	}

	settlePendingSurplus(state)

	var nextTotalBTokens, tmp, absDelta uint256.Int
	nextTotalBTokens.Sub(val(state.TotalBTokens), deltaCirc) // signed
	if state.TotalBTokens != nil {
		state.TotalBTokens = floor0(&nextTotalBTokens)
	}
	if state.TotalReserves != nil {
		tmp.Sub(state.TotalReserves, reserveDelta) // signed
		tmp.Sub(&tmp, fee)                         // signed
		state.TotalReserves = floor0(&tmp)
	}
	recordPendingLiquidityFee(state, &nextTotalBTokens, fee)

	absDelta.Abs(deltaCirc)
	if deltaCirc.Sign() > 0 {
		tmp.Add(val(state.QuoteBlockBuyDeltaCirc), &absDelta)
		state.QuoteBlockBuyDeltaCirc = floor0(&tmp)
	} else if deltaCirc.Sign() < 0 {
		tmp.Add(val(state.QuoteBlockSellDeltaCirc), &absDelta)
		state.QuoteBlockSellDeltaCirc = floor0(&tmp)
	}
	if state.MaxSellDelta != nil {
		tmp.Sub(state.MaxSellDelta, &absDelta) // signed
		state.MaxSellDelta = floor0(&tmp)
	}
}

func surplusThreshold(state *QuoteState) (threshold uint256.Int) {
	threshold.MulDivOverflow(val(state.TotalSupply), surplusThresholdPct, wad)
	return threshold
}

func settlePendingSurplus(state *QuoteState) {
	if !state.SettlePendingSurplus || state.TotalReserves == nil || state.PendingSurplus == nil || state.PendingSurplus.IsZero() {
		state.SettlePendingSurplus = false
		return
	}
	bufferThreshold := surplusThreshold(state)
	if val(state.TotalBTokens).Lt(&bufferThreshold) {
		state.TotalReserves = new(uint256.Int).Add(state.TotalReserves, state.PendingSurplus)
	}
	state.PendingSurplus = uint256.NewInt(0)
	state.SettlePendingSurplus = false
}

func recordPendingLiquidityFee(state *QuoteState, nextTotalBTokens, fee *uint256.Int) {
	if fee.Sign() <= 0 || state.PendingSurplus == nil {
		return
	}
	bufferThreshold := surplusThreshold(state)
	if !nextTotalBTokens.Slt(&bufferThreshold) {
		return
	}
	var liquidityFee uint256.Int
	liquidityFee.MulDivOverflow(fee, val(state.LiquidityFeePct), wad)
	if !liquidityFee.IsZero() {
		state.PendingSurplus = liquidityFee.Add(state.PendingSurplus, &liquidityFee).Clone()
	}
}

func cloneQuoteState(state *QuoteState) *QuoteState {
	if state == nil {
		return nil
	}
	cloned := *state
	cloned.TotalSupply = cloneU(state.TotalSupply)
	cloned.TotalBTokens = cloneU(state.TotalBTokens)
	cloned.TotalReserves = cloneU(state.TotalReserves)
	cloned.QuoteBlockBuyDeltaCirc = cloneU(state.QuoteBlockBuyDeltaCirc)
	cloned.QuoteBlockSellDeltaCirc = cloneU(state.QuoteBlockSellDeltaCirc)
	cloned.LiquidityFeePct = cloneU(state.LiquidityFeePct)
	cloned.PendingSurplus = cloneU(state.PendingSurplus)
	cloned.MaxSellDelta = cloneU(state.MaxSellDelta)
	cloned.SnapshotActivePrice = cloneU(state.SnapshotActivePrice)
	cloned.SnapshotCurveParams = cloneCurveParams(state.SnapshotCurveParams)
	return &cloned
}

func cloneCurveParams(params CurveParams) CurveParams {
	params.BLV = cloneU(params.BLV)
	params.Circ = cloneU(params.Circ)
	params.Supply = cloneU(params.Supply)
	params.SwapFee = cloneU(params.SwapFee)
	params.Reserves = cloneU(params.Reserves)
	params.TotalSupply = cloneU(params.TotalSupply)
	params.ConvexityExp = cloneU(params.ConvexityExp)
	params.LastInvariant = cloneU(params.LastInvariant)
	return params
}

func cloneU(x *uint256.Int) *uint256.Int {
	if x == nil {
		return nil
	}
	return x.Clone()
}
