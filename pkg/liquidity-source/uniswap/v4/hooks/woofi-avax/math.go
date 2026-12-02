package woofiavax

import (
	"math/big"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	uniswapv4 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v4"
)

const (
	maxTokenDecimals = 36
	maxPriceDecimals = 18
)

var (
	u1e5  = uint256.NewInt(wooFeeDenominator)
	u1e18 = uint256.NewInt(1_000_000_000_000_000_000)
)

func (h *Hook) validateReady() error {
	if h.WooPP == (common.Address{}) || h.QuoteIdx > 2 || h.FeePips > maxAuthorFeePips {
		return ErrInvalidState
	}
	if h.Paused {
		return ErrPoolPaused
	}
	if h.OraclePaused {
		return ErrOraclePaused
	}
	return nil
}

func (h *Hook) quoteExactIn(zeroForOne bool, amountIn uint256.Int) (uint256.Int, swapState, error) {
	if err := h.validateReady(); err != nil {
		return uint256.Int{}, swapState{}, err
	}
	if amountIn.IsZero() || amountIn.BitLen() > 127 {
		return uint256.Int{}, swapState{}, ErrInvalidAmount
	}

	inIdx, outIdx := 0, 1
	if !zeroForOne {
		inIdx, outIdx = 1, 0
	}

	// WooPPV2Aggregator._checkCapBal: requires live balance >= tracked reserve,
	// then checks both tracked reserve and live balance against capBal - amountIn.
	tokIn := h.State.Tokens[inIdx]
	if tokIn.Balance.Lt(&tokIn.Reserve) {
		return uint256.Int{}, swapState{}, ErrInsufficientInputReserve
	}
	if amountIn.Gt(&tokIn.CapBal) {
		return uint256.Int{}, swapState{}, ErrCapBalanceExceeded
	}
	var capRem uint256.Int
	capRem.Sub(&tokIn.CapBal, &amountIn)
	if tokIn.Reserve.Gt(&capRem) || tokIn.Balance.Gt(&capRem) {
		return uint256.Int{}, swapState{}, ErrCapBalanceExceeded
	}

	next := h.State
	var (
		grossOut uint256.Int
		err      error
	)
	qIdx := int(h.QuoteIdx)
	switch {
	case inIdx == qIdx:
		grossOut, err = h.sellQuote(&next, outIdx, amountIn)
	case outIdx == qIdx:
		grossOut, err = h.sellBase(&next, inIdx, amountIn)
	default:
		grossOut, err = h.swapBaseToBase(&next, inIdx, outIdx, amountIn)
	}
	if err != nil {
		return uint256.Int{}, swapState{}, err
	}

	if grossOut.IsZero() {
		return uint256.Int{}, swapState{}, ErrAmountOutZero
	}
	if grossOut.BitLen() > 127 {
		return uint256.Int{}, swapState{}, ErrInvalidAmount
	}

	tokOut := h.State.Tokens[outIdx]
	if grossOut.Gt(&tokOut.Reserve) || grossOut.Gt(&tokOut.Balance) {
		return uint256.Int{}, swapState{}, ErrInsufficientReserve
	}

	// WooPPV2Aggregator.sourceQuote fail-closed check when base->quote feeRate != 0
	// against min(reserveOut, balanceOut).
	if tokIn.FeeRate != 0 && outIdx == qIdx {
		if uint64(tokIn.FeeRate) >= wooFeeDenominator {
			return uint256.Int{}, swapState{}, ErrInvalidState
		}
		var maxRaw, denom uint256.Int
		if _, overflow := maxRaw.MulOverflow(&grossOut, u1e5); overflow {
			return uint256.Int{}, swapState{}, ErrArithmeticOverflow
		}
		denom.SetUint64(wooFeeDenominator - uint64(tokIn.FeeRate))
		maxRaw.Div(&maxRaw, &denom)
		if maxRaw.Gt(&tokOut.Reserve) || maxRaw.Gt(&tokOut.Balance) {
			return uint256.Int{}, swapState{}, ErrInsufficientReserve
		}
	}

	// Author fee: floor(grossOut * feePips / 1e6).
	var authorFee, afterAuthor uint256.Int
	if h.FeePips > 0 {
		var pips, denom uint256.Int
		pips.SetUint64(uint64(h.FeePips))
		denom.SetUint64(pipsDenominator)
		if _, overflow := authorFee.MulOverflow(&grossOut, &pips); overflow {
			return uint256.Int{}, swapState{}, ErrArithmeticOverflow
		}
		authorFee.Div(&authorFee, &denom)
	}
	afterAuthor.Sub(&grossOut, &authorFee)
	if afterAuthor.IsZero() {
		return uint256.Int{}, swapState{}, ErrAmountOutZero
	}

	// Uniswap v4 ProtocolFees: ceil(afterAuthor * protocolFee / 1e6).
	pFee := h.ProtocolFee[0]
	if !zeroForOne {
		pFee = h.ProtocolFee[1]
	}
	netOut := afterAuthor
	if pFee > 0 {
		if pFee >= pipsDenominator {
			return uint256.Int{}, swapState{}, ErrInvalidState
		}
		pFeeAmt, overflow := mulDivRoundingUp(&afterAuthor, uint64(pFee), pipsDenominator)
		if overflow {
			return uint256.Int{}, swapState{}, ErrArithmeticOverflow
		}
		if !afterAuthor.Gt(&pFeeAmt) {
			return uint256.Int{}, swapState{}, ErrAmountOutZero
		}
		netOut.Sub(&afterAuthor, &pFeeAmt)
	}

	// Update live ERC-20 balances held by WooPPV2: +amountIn on input, -grossOut on output.
	if _, overflow := next.Tokens[inIdx].Balance.AddOverflow(&h.State.Tokens[inIdx].Balance, &amountIn); overflow {
		return uint256.Int{}, swapState{}, ErrArithmeticOverflow
	}
	next.Tokens[outIdx].Balance.Sub(&h.State.Tokens[outIdx].Balance, &grossOut)

	return netOut, next, nil
}

func (h *Hook) quoteExactOut(zeroForOne bool, amountOut uint256.Int) (uint256.Int, swapState, error) {
	if err := h.validateReady(); err != nil {
		return uint256.Int{}, swapState{}, err
	}
	if amountOut.IsZero() || amountOut.BitLen() > 127 {
		return uint256.Int{}, swapState{}, ErrInvalidAmount
	}

	inBig, err := uniswapv4.MinAmountIn(amountOut.ToBig(), nil, func(amountIn *big.Int) (*big.Int, error) {
		var in uint256.Int
		if in.SetFromBig(amountIn) || in.BitLen() > 127 {
			return nil, ErrInvalidAmount
		}
		out, _, err := h.quoteExactIn(zeroForOne, in)
		if err != nil {
			return nil, err
		}
		return out.ToBig(), nil
	})
	if err != nil {
		return uint256.Int{}, swapState{}, err
	}

	var in uint256.Int
	if in.SetFromBig(inBig) || in.BitLen() > 127 {
		return uint256.Int{}, swapState{}, ErrInvalidAmount
	}
	_, next, err := h.quoteExactIn(zeroForOne, in)
	if err != nil {
		return uint256.Int{}, swapState{}, err
	}
	return in, next, nil
}

func (h *Hook) sellQuote(next *swapState, baseIdx int, quoteAmount uint256.Int) (uint256.Int, error) {
	qIdx := int(h.QuoteIdx)
	baseInfo := next.Tokens[baseIdx]
	quoteInfo := next.Tokens[qIdx]

	var swapFee, netQuote uint256.Int
	if baseInfo.FeeRate > 0 {
		var rate uint256.Int
		rate.SetUint64(uint64(baseInfo.FeeRate))
		if _, overflow := swapFee.MulOverflow(&quoteAmount, &rate); overflow {
			return uint256.Int{}, ErrArithmeticOverflow
		}
		swapFee.Div(&swapFee, u1e5)
	}
	if quoteAmount.Lt(&swapFee) {
		return uint256.Int{}, ErrArithmeticOverflow
	}
	netQuote.Sub(&quoteAmount, &swapFee)

	st := h.wooracleState(next, baseIdx)
	baseAmount, newPrice, newMaxNotional, newMaxGamma, err := h.calcBaseAmountSellQuote(next, baseIdx, netQuote, st)
	if err != nil {
		return uint256.Int{}, err
	}
	if baseInfo.Reserve.Lt(&baseAmount) {
		return uint256.Int{}, ErrInsufficientReserve
	}

	if _, overflow := next.Tokens[qIdx].Reserve.AddOverflow(&quoteInfo.Reserve, &netQuote); overflow {
		return uint256.Int{}, ErrArithmeticOverflow
	}
	next.Tokens[baseIdx].Reserve.Sub(&baseInfo.Reserve, &baseAmount)
	next.Tokens[baseIdx].MaxNotionalSwap = newMaxNotional
	next.Tokens[baseIdx].MaxGamma = newMaxGamma
	next.Oracle[baseIdx].Price = newPrice

	return baseAmount, nil
}

func (h *Hook) sellBase(next *swapState, baseIdx int, baseAmount uint256.Int) (uint256.Int, error) {
	qIdx := int(h.QuoteIdx)
	baseInfo := next.Tokens[baseIdx]
	quoteInfo := next.Tokens[qIdx]

	st := h.wooracleState(next, baseIdx)
	rawQuote, newPrice, newMaxNotional, newMaxGamma, err := h.calcQuoteAmountSellBase(next, baseIdx, baseAmount, st)
	if err != nil {
		return uint256.Int{}, err
	}

	var swapFee, netQuote uint256.Int
	if baseInfo.FeeRate > 0 {
		var rate uint256.Int
		rate.SetUint64(uint64(baseInfo.FeeRate))
		if _, overflow := swapFee.MulOverflow(&rawQuote, &rate); overflow {
			return uint256.Int{}, ErrArithmeticOverflow
		}
		swapFee.Div(&swapFee, u1e5)
	}
	if rawQuote.Lt(&swapFee) {
		return uint256.Int{}, ErrArithmeticOverflow
	}
	netQuote.Sub(&rawQuote, &swapFee)

	// WooPPV2._sellBase debits quote reserve by rawQuote (= netQuote + swapFee).
	if quoteInfo.Reserve.Lt(&rawQuote) {
		return uint256.Int{}, ErrInsufficientReserve
	}

	if _, overflow := next.Tokens[baseIdx].Reserve.AddOverflow(&baseInfo.Reserve, &baseAmount); overflow {
		return uint256.Int{}, ErrArithmeticOverflow
	}
	next.Tokens[qIdx].Reserve.Sub(&quoteInfo.Reserve, &rawQuote)
	next.Tokens[baseIdx].MaxNotionalSwap = newMaxNotional
	next.Tokens[baseIdx].MaxGamma = newMaxGamma
	next.Oracle[baseIdx].Price = newPrice

	return netQuote, nil
}

func (h *Hook) swapBaseToBase(next *swapState, base1Idx, base2Idx int, base1Amount uint256.Int) (uint256.Int, error) {
	qIdx := int(h.QuoteIdx)
	st1 := h.wooracleState(next, base1Idx)
	st2 := h.wooracleState(next, base2Idx)

	spread := max(st1.Spread, st2.Spread) / 2
	st1.Spread = spread
	st2.Spread = spread

	feeRate := max(next.Tokens[base1Idx].FeeRate, next.Tokens[base2Idx].FeeRate)

	rawQuote, newPrice1, newMaxNotional1, newMaxGamma1, err := h.calcQuoteAmountSellBase(next, base1Idx, base1Amount, st1)
	if err != nil {
		return uint256.Int{}, err
	}

	var swapFee, netQuote uint256.Int
	if feeRate > 0 {
		var rate uint256.Int
		rate.SetUint64(uint64(feeRate))
		if _, overflow := swapFee.MulOverflow(&rawQuote, &rate); overflow {
			return uint256.Int{}, ErrArithmeticOverflow
		}
		swapFee.Div(&swapFee, u1e5)
	}
	if rawQuote.Lt(&swapFee) {
		return uint256.Int{}, ErrArithmeticOverflow
	}
	netQuote.Sub(&rawQuote, &swapFee)

	if next.Tokens[qIdx].Reserve.Lt(&swapFee) {
		return uint256.Int{}, ErrInsufficientReserve
	}

	base2Amount, newPrice2, newMaxNotional2, newMaxGamma2, err := h.calcBaseAmountSellQuote(next, base2Idx, netQuote, st2)
	if err != nil {
		return uint256.Int{}, err
	}

	if next.Tokens[base2Idx].Reserve.Lt(&base2Amount) {
		return uint256.Int{}, ErrInsufficientReserve
	}

	if _, overflow := next.Tokens[base1Idx].Reserve.AddOverflow(&next.Tokens[base1Idx].Reserve, &base1Amount); overflow {
		return uint256.Int{}, ErrArithmeticOverflow
	}
	next.Tokens[base2Idx].Reserve.Sub(&next.Tokens[base2Idx].Reserve, &base2Amount)
	next.Tokens[qIdx].Reserve.Sub(&next.Tokens[qIdx].Reserve, &swapFee)

	next.Tokens[base1Idx].MaxNotionalSwap = newMaxNotional1
	next.Tokens[base1Idx].MaxGamma = newMaxGamma1
	next.Oracle[base1Idx].Price = newPrice1

	next.Tokens[base2Idx].MaxNotionalSwap = newMaxNotional2
	next.Tokens[base2Idx].MaxGamma = newMaxGamma2
	next.Oracle[base2Idx].Price = newPrice2

	return base2Amount, nil
}

type resolvedState struct {
	Price      uint256.Int
	Spread     uint64
	Coeff      uint64
	WoFeasible bool
}

func (h *Hook) wooracleState(st *swapState, baseIdx int) resolvedState {
	o := st.Oracle[baseIdx]
	price, feasible := h.wooraclePrice(st, baseIdx)
	return resolvedState{
		Price:      price,
		Spread:     o.Spread,
		Coeff:      o.Coeff,
		WoFeasible: feasible,
	}
}

// wooraclePrice mirrors WooracleV2_2.price(base).
func (h *Hook) wooraclePrice(st *swapState, baseIdx int) (uint256.Int, bool) {
	woPrice := st.Oracle[baseIdx].Price
	cloPrice := h.cloPriceInQuote(st, baseIdx)

	now := h.now()
	woFeasible := !woPrice.IsZero() && h.Timestamp >= 0 && h.StaleDuration >= 0 &&
		(now <= h.Timestamp || now-h.Timestamp <= h.StaleDuration)

	var woPriceInBound bool
	if cloPrice.IsZero() {
		woPriceInBound = true
	} else if h.Bound <= 1_000_000_000_000_000_000 {
		var bound, factor, lower, upper uint256.Int
		bound.SetUint64(h.Bound)
		factor.Sub(u1e18, &bound)
		_, ov1 := lower.MulDivOverflow(&cloPrice, &factor, u1e18)
		factor.Add(u1e18, &bound)
		_, ov2 := upper.MulDivOverflow(&cloPrice, &factor, u1e18)
		if !ov1 && !ov2 {
			woPriceInBound = !woPrice.Lt(&lower) && !woPrice.Gt(&upper)
		}
	}

	if woFeasible {
		return woPrice, woPriceInBound
	}

	if !st.Oracle[baseIdx].CloPreferred || cloPrice.IsZero() {
		return uint256.Int{}, false
	}
	return cloPrice, true
}

func (h *Hook) cloPriceInQuote(st *swapState, baseIdx int) uint256.Int {
	qIdx := int(h.QuoteIdx)
	baseClo := st.Oracle[baseIdx]
	quoteClo := st.Oracle[qIdx]
	if !baseClo.HasClo || !quoteClo.HasClo || baseClo.CloAnswer.IsZero() || quoteClo.CloAnswer.IsZero() {
		return uint256.Int{}
	}
	if quoteClo.PriceDec > maxPriceDecimals {
		return uint256.Int{}
	}
	coeff := number.TenPow(quoteClo.PriceDec)
	var out uint256.Int
	if _, overflow := out.MulDivOverflow(&baseClo.CloAnswer, coeff, &quoteClo.CloAnswer); overflow {
		return uint256.Int{}
	}
	return out
}

func (h *Hook) decimals(st *swapState, baseIdx int) (priceDec, quoteDec, baseDec *uint256.Int, err error) {
	qIdx := int(h.QuoteIdx)
	pDec := st.Oracle[baseIdx].PriceDec
	qDec := st.Tokens[qIdx].Decimals
	bDec := st.Tokens[baseIdx].Decimals
	if pDec > maxPriceDecimals || qDec > maxTokenDecimals || bDec > maxTokenDecimals {
		return nil, nil, nil, ErrInvalidState
	}
	return number.TenPow(pDec), number.TenPow(qDec), number.TenPow(bDec), nil
}

// calcBaseAmountSellQuote mirrors WooPPV2._calcBaseAmountSellQuote.
func (h *Hook) calcBaseAmountSellQuote(
	st *swapState,
	baseIdx int,
	quoteAmount uint256.Int,
	oracle resolvedState,
) (baseAmount, newPrice, newMaxNotional, newMaxGamma uint256.Int, err error) {
	if !oracle.WoFeasible {
		return baseAmount, newPrice, newMaxNotional, newMaxGamma, ErrOracleNotFeasible
	}
	if oracle.Price.IsZero() {
		return baseAmount, newPrice, newMaxNotional, newMaxGamma, ErrOraclePriceNotPositive
	}

	priceDec, quoteDec, baseDec, err := h.decimals(st, baseIdx)
	if err != nil {
		return baseAmount, newPrice, newMaxNotional, newMaxGamma, err
	}

	tokBase := st.Tokens[baseIdx]
	if quoteAmount.Gt(&tokBase.MaxNotionalSwap) {
		return baseAmount, newPrice, newMaxNotional, newMaxGamma, ErrNotionalExceedsLimit
	}

	// gamma = k * quoteAmount / quoteDec (18 decimals)
	var coeff, gamma uint256.Int
	coeff.SetUint64(oracle.Coeff)
	if _, overflow := gamma.MulOverflow(&quoteAmount, &coeff); overflow {
		return baseAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	gamma.Div(&gamma, quoteDec)
	if gamma.Gt(&tokBase.MaxGamma) {
		return baseAmount, newPrice, newMaxNotional, newMaxGamma, ErrGammaExceedsLimit
	}

	var spread, oneMinusGamma, factor uint256.Int
	spread.SetUint64(oracle.Spread)
	if !u1e18.Gt(&gamma) {
		return baseAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	oneMinusGamma.Sub(u1e18, &gamma)
	if oneMinusGamma.Lt(&spread) {
		return baseAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	factor.Sub(&oneMinusGamma, &spread)

	// baseAmount = (((quoteAmount * baseDec * priceDec) * (1e18 - gamma - spread)) / price) / (1e18 * quoteDec)
	var scale, num, denom uint256.Int
	if _, overflow := scale.MulOverflow(baseDec, priceDec); overflow {
		return baseAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	if _, overflow := num.MulOverflow(&quoteAmount, &scale); overflow {
		return baseAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	if _, overflow := num.MulOverflow(&num, &factor); overflow {
		return baseAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	num.Div(&num, &oracle.Price)
	if _, overflow := denom.MulOverflow(u1e18, quoteDec); overflow {
		return baseAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	baseAmount.Div(&num, &denom)

	// newPrice = 1e18 * price / (1e18 - gamma)
	if _, overflow := newPrice.MulOverflow(u1e18, &oracle.Price); overflow {
		return baseAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	newPrice.Div(&newPrice, &oneMinusGamma)

	newMaxNotional.Sub(&tokBase.MaxNotionalSwap, &quoteAmount)
	newMaxGamma.Sub(&tokBase.MaxGamma, &gamma)
	return baseAmount, newPrice, newMaxNotional, newMaxGamma, nil
}

// calcQuoteAmountSellBase mirrors WooPPV2._calcQuoteAmountSellBase.
func (h *Hook) calcQuoteAmountSellBase(
	st *swapState,
	baseIdx int,
	baseAmount uint256.Int,
	oracle resolvedState,
) (quoteAmount, newPrice, newMaxNotional, newMaxGamma uint256.Int, err error) {
	if !oracle.WoFeasible {
		return quoteAmount, newPrice, newMaxNotional, newMaxGamma, ErrOracleNotFeasible
	}
	if oracle.Price.IsZero() {
		return quoteAmount, newPrice, newMaxNotional, newMaxGamma, ErrOraclePriceNotPositive
	}

	priceDec, quoteDec, baseDec, err := h.decimals(st, baseIdx)
	if err != nil {
		return quoteAmount, newPrice, newMaxNotional, newMaxGamma, err
	}

	tokBase := st.Tokens[baseIdx]

	var bpScale, baseTimesPrice, notionalSwap uint256.Int
	if _, overflow := bpScale.MulOverflow(baseDec, priceDec); overflow {
		return quoteAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	if _, overflow := baseTimesPrice.MulOverflow(&baseAmount, &oracle.Price); overflow {
		return quoteAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	if _, overflow := notionalSwap.MulOverflow(&baseTimesPrice, quoteDec); overflow {
		return quoteAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	notionalSwap.Div(&notionalSwap, &bpScale)
	if notionalSwap.Gt(&tokBase.MaxNotionalSwap) {
		return quoteAmount, newPrice, newMaxNotional, newMaxGamma, ErrNotionalExceedsLimit
	}

	// gamma = k * price * baseAmount / (baseDec * priceDec)
	var coeff, gamma uint256.Int
	coeff.SetUint64(oracle.Coeff)
	if _, overflow := gamma.MulOverflow(&baseTimesPrice, &coeff); overflow {
		return quoteAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	gamma.Div(&gamma, &bpScale)
	if gamma.Gt(&tokBase.MaxGamma) {
		return quoteAmount, newPrice, newMaxNotional, newMaxGamma, ErrGammaExceedsLimit
	}

	var spread, oneMinusGamma, factor uint256.Int
	spread.SetUint64(oracle.Spread)
	if u1e18.Lt(&gamma) {
		return quoteAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	oneMinusGamma.Sub(u1e18, &gamma)
	if oneMinusGamma.Lt(&spread) {
		return quoteAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	factor.Sub(&oneMinusGamma, &spread)

	// quoteAmount = (((baseAmount * price * quoteDec) / priceDec) * (1e18 - gamma - spread)) / 1e18 / baseDec
	var num uint256.Int
	if _, overflow := num.MulOverflow(&baseTimesPrice, quoteDec); overflow {
		return quoteAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	num.Div(&num, priceDec)
	if _, overflow := num.MulOverflow(&num, &factor); overflow {
		return quoteAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	num.Div(&num, u1e18)
	quoteAmount.Div(&num, baseDec)

	// newPrice = (1e18 - gamma) * price / 1e18
	if _, overflow := newPrice.MulOverflow(&oneMinusGamma, &oracle.Price); overflow {
		return quoteAmount, newPrice, newMaxNotional, newMaxGamma, ErrArithmeticOverflow
	}
	newPrice.Div(&newPrice, u1e18)

	newMaxNotional.Sub(&tokBase.MaxNotionalSwap, &notionalSwap)
	newMaxGamma.Sub(&tokBase.MaxGamma, &gamma)
	return quoteAmount, newPrice, newMaxNotional, newMaxGamma, nil
}

func mulDivRoundingUp(a *uint256.Int, b, denom uint64) (uint256.Int, bool) {
	var bv, prod, q, rem, d uint256.Int
	bv.SetUint64(b)
	d.SetUint64(denom)
	if _, overflow := prod.MulOverflow(a, &bv); overflow {
		return uint256.Int{}, true
	}
	q.DivMod(&prod, &d, &rem)
	if !rem.IsZero() {
		if _, overflow := q.AddOverflow(&q, uint256.NewInt(1)); overflow {
			return uint256.Int{}, true
		}
	}
	return q, false
}
