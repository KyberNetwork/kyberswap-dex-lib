package dexT1

import (
	"errors"
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// uint256 port of poolT1 coreModule/main.sol _swapIn pricing (the CalcAmountOut hot path). Reserves
// are big.Int at the struct boundary; every amount, fee, routing, reserve-ratio and oracle-price
// computation runs in uint256/big256 with no per-leg big.Int allocation. big.Int appears only to
// return amountOut, to hand native deltas to evolve, and for the legacy (no ChainState) write-back.

var (
	fu1e6     = toU256(SixDecimals)
	fu100     = toU256(TwoDecimals)
	fu5       = toU256(MaxPriceDiff)
	fu1e8     = toU256(EightDecimals)
	fu1e18    = toU256(bI1e18)
	fu5e16    = toU256(big.NewInt(5e16))
	fuMinSwap = toU256(MinSwapLiquidity)
	uX96      = toU256(bX96)
	uX128     = toU256(bX128)
)

// uSet loads a non-negative big.Int into dst, reporting true on nil-negative/overflow. nil loads 0.
func uSet(dst *uint256.Int, b *big.Int) bool {
	if b == nil {
		dst.Clear()
		return false
	}
	return b.Sign() < 0 || dst.SetFromBig(b)
}

func toAdjustU(amount *uint256.Int, decimals int64) uint256.Int {
	diff := decimals - DexAmountsDecimals
	var r uint256.Int
	switch {
	case diff == 0:
		return *amount
	case diff > 0:
		r.Div(amount, &fPow10[diff])
	default:
		r.Mul(amount, &fPow10[-diff])
	}
	return r
}

func fromAdjustU(amount *uint256.Int, decimals int64) uint256.Int {
	diff := decimals - DexAmountsDecimals
	var r uint256.Int
	switch {
	case diff == 0:
		return *amount
	case diff < 0:
		r.Div(amount, &fPow10[-diff])
	default:
		r.Mul(amount, &fPow10[diff])
	}
	return r
}

func getAmountOutU(amountIn, iReserveIn, iReserveOut *uint256.Int) (uint256.Int, bool) {
	var num, den uint256.Int
	if _, o := num.MulOverflow(amountIn, iReserveOut); o {
		return num, false
	}
	if _, o := den.AddOverflow(iReserveIn, amountIn); o || den.IsZero() {
		return num, false
	}
	num.Div(&num, &den)
	return num, true
}

func feeMulU(amt, feeFactor *uint256.Int) uint256.Int {
	var r uint256.Int
	big256.MulDivDown(&r, amt, feeFactor, &fu1e6)
	return r
}

// swapRoutingInU is the uint256 routing core: (a, negative, ok). ok=false on a 256-bit overflow,
// where the chain's checked arithmetic panics.
func swapRoutingInU(t, x, y, x2, y2 *uint256.Int) (uint256.Int, bool, bool) {
	var xyRoot, x2y2Root, tmp, pos, neg, rem uint256.Int
	if _, o := xyRoot.MulOverflow(x, y); o {
		return xyRoot, false, false
	} else if _, o = xyRoot.MulOverflow(&xyRoot, u1e18); o {
		return xyRoot, false, false
	} else if _, o = x2y2Root.MulOverflow(x2, y2); o {
		return xyRoot, false, false
	} else if _, o = x2y2Root.MulOverflow(&x2y2Root, u1e18); o {
		return xyRoot, false, false
	}
	xyRoot.Sqrt(&xyRoot)
	x2y2Root.Sqrt(&x2y2Root)
	if _, o := pos.MulOverflow(y2, &xyRoot); o {
		return xyRoot, false, false
	} else if _, o = tmp.MulOverflow(t, &xyRoot); o {
		return xyRoot, false, false
	} else if _, o = pos.AddOverflow(&pos, &tmp); o {
		return xyRoot, false, false
	} else if _, o = neg.MulOverflow(y, &x2y2Root); o {
		return xyRoot, false, false
	}
	tmp.Add(&xyRoot, &x2y2Root)
	if tmp.IsZero() {
		return xyRoot, false, false
	}
	if pos.Cmp(&neg) >= 0 {
		pos.Sub(&pos, &neg)
		pos.Div(&pos, &tmp)
		return pos, false, true
	}
	neg.Sub(&neg, &pos)
	neg.DivMod(&neg, &tmp, &rem)
	if !rem.IsZero() {
		neg.AddUint64(&neg, 1)
	}
	return neg, true, true
}

func verifyToken0U(token0Reserves, token1Reserves, price *uint256.Int) bool {
	var den, q uint256.Int
	den.Mul(price, &fuMinSwap)
	if den.IsZero() {
		return false
	}
	big256.MulDivDown(&q, token1Reserves, &fu1e27, &den)
	return token0Reserves.Cmp(&q) >= 0
}

func verifyToken1U(token0Reserves, token1Reserves, price *uint256.Int) bool {
	var den, q uint256.Int
	den.Mul(&fu1e27, &fuMinSwap)
	big256.MulDivDown(&q, token0Reserves, price, &den)
	return token1Reserves.Cmp(&q) >= 0
}

func verifyReservesU(swap0To1 bool, realIn, realOut, amtIn, amtOut, centerPrice *uint256.Int) bool {
	var newIn, newOut uint256.Int
	newIn.Add(realIn, amtIn)
	if amtOut.Cmp(realOut) > 0 {
		return false
	}
	newOut.Sub(realOut, amtOut)
	if swap0To1 {
		return verifyToken1U(&newIn, &newOut, centerPrice)
	}
	return verifyToken0U(&newOut, &newIn, centerPrice)
}

// poolNewPrice returns the current (old) and post-swap (new) pool price at 1e27 for the leg that
// carries the swap (collateral when depositScaled > paybackScaled, else debt), mirroring the price
// the chain feeds to _updateOracle. ok=false on a zero/negative divisor (chain arithmetic panic).
func poolNewPrice(swap0To1 bool, iIn, iOut, scaled, out *uint256.Int) (oldPrice, newPrice uint256.Int, ok bool) {
	if iIn.IsZero() || iOut.IsZero() || out.Cmp(iOut) > 0 {
		return oldPrice, newPrice, false
	}
	var num, den uint256.Int
	if swap0To1 {
		big256.MulDivDown(&oldPrice, iOut, &fu1e27, iIn)
		num.Sub(iOut, out)
		den.Add(iIn, scaled)
		big256.MulDivDown(&newPrice, &num, &fu1e27, &den)
	} else {
		big256.MulDivDown(&oldPrice, iIn, &fu1e27, iOut)
		num.Add(iIn, scaled)
		den.Sub(iOut, out)
		if den.IsZero() {
			return oldPrice, newPrice, false
		}
		big256.MulDivDown(&newPrice, &num, &fu1e27, &den)
	}
	return oldPrice, newPrice, true
}

// oraclePriceCheck mirrors _priceDiffCheck: priceDiff = 1e18 - old*1e18/new; revert when |priceDiff|
// exceeds ORACLE_LIMIT (5e16). A rise <= 5.263% or a fall <= 4.7619% of the stored price is allowed.
func oraclePriceCheck(oldPrice, newPrice *uint256.Int) error {
	if newPrice.IsZero() {
		return ErrReservesMathPanic
	}
	var ratio, diff uint256.Int
	big256.MulDivDown(&ratio, oldPrice, &fu1e18, newPrice)
	if ratio.Cmp(&fu1e18) >= 0 {
		diff.Sub(&ratio, &fu1e18)
	} else {
		diff.Sub(&fu1e18, &ratio)
	}
	if diff.Cmp(&fu5e16) > 0 {
		return ErrOracleUpdateHugeSwapDiff
	}
	return nil
}

// centerPriceCheck mirrors the same-block CenterPriceOutOfRange guard: the center price must stay
// within [old*(1e8-1)/1e8, old*(1e8+1)/1e8].
func centerPriceCheck(centerPrice, oldCenter *uint256.Int) error {
	var lo, hi, m uint256.Int
	m.Sub(&fu1e8, fuOne)
	big256.MulDivDown(&lo, oldCenter, &m, &fu1e8)
	m.Add(&fu1e8, fuOne)
	big256.MulDivDown(&hi, oldCenter, &m, &fu1e8)
	if centerPrice.Cmp(&lo) < 0 || centerPrice.Cmp(&hi) > 0 {
		return ErrCenterPriceOutOfRange
	}
	return nil
}

// checkSwapPriceU applies the chain's exact oracle bound when the dexVariables snapshot is tracked,
// else the conservative 5% pool-price bound. It returns the new price for the oracle evolve.
func checkSwapPriceU(swap0To1 bool, colIIn, colIOut, debtIIn, debtIOut, depositScaled, paybackScaled, outCol, outDebt *uint256.Int,
	cs *ChainState, centerPrice *uint256.Int) (uint256.Int, error) {
	var oldPrice, newPrice uint256.Int
	var ok bool
	if depositScaled.Cmp(paybackScaled) > 0 {
		oldPrice, newPrice, ok = poolNewPrice(swap0To1, colIIn, colIOut, depositScaled, outCol)
	} else {
		oldPrice, newPrice, ok = poolNewPrice(swap0To1, debtIIn, debtIOut, paybackScaled, outDebt)
	}
	if !ok {
		return newPrice, ErrReservesMathPanic
	}

	if cs != nil && cs.OracleLastPrice != nil {
		var storedOld uint256.Int
		// Same-block branch only for a swap AFTER one already applied to this snapshot: the first
		// swap of a route executes in a later block than the snapshot, even when the pool's last
		// on-chain swap shares the snapshot block (Timestamp == OracleLastSwapTime).
		if cs.Timestamp-cs.OracleLastSwapTime == 0 && cs.oracleEvolved {
			var oc uint256.Int
			if uSet(&oc, cs.OracleCenterPrice) {
				return newPrice, ErrReservesMathPanic
			}
			if err := centerPriceCheck(centerPrice, &oc); err != nil {
				return newPrice, err
			}
			if uSet(&storedOld, cs.OracleOlderPrice) {
				return newPrice, ErrReservesMathPanic
			}
		} else if uSet(&storedOld, cs.OracleLastPrice) {
			return newPrice, ErrReservesMathPanic
		}
		return newPrice, oraclePriceCheck(&storedOld, &newPrice)
	}

	var diff, maxDiff uint256.Int
	if oldPrice.Cmp(&newPrice) >= 0 {
		diff.Sub(&oldPrice, &newPrice)
	} else {
		diff.Sub(&newPrice, &oldPrice)
	}
	big256.MulDivDown(&maxDiff, &oldPrice, &fu5, &fu100)
	if diff.Cmp(&maxDiff) > 0 {
		return newPrice, ErrInsufficientMaxPrice
	}
	return newPrice, nil
}

// compressDecodeU is the value the chain stores and re-reads for toBigNumber(32, 8, ROUND_DOWN):
// drop the low bits beyond a 32-bit mantissa. Used to evolve the oracle price words wei-exactly.
func compressDecodeU(v *uint256.Int) uint256.Int {
	bl := uint(v.BitLen())
	if bl <= 32 {
		return *v
	}
	var r uint256.Int
	exp := bl - 32
	r.Rsh(v, exp)
	r.Lsh(&r, exp)
	return r
}

// evolveOracleU mirrors _updateOracle's price/timestamp evolution on the decoded snapshot. Same block
// (a swap after one already applied to this snapshot): only lastPrice advances. New block — always
// the case for the first swap applied to a snapshot, which executes later than the snapshot block:
// older<-last, last<-compress(new), center<-compress(center), time<-now. Oracle history bits never
// feed back into pricing.
func evolveOracleU(cs *ChainState, newPrice, centerPrice *uint256.Int) {
	cn := compressDecodeU(newPrice)
	last := cn.ToBig()
	if cs.Timestamp-cs.OracleLastSwapTime == 0 && cs.oracleEvolved {
		cs.OracleLastPrice = last
		return
	}
	cs.OracleOlderPrice = cs.OracleLastPrice
	cs.OracleLastPrice = last
	cc := compressDecodeU(centerPrice)
	cs.OracleCenterPrice = cc.ToBig()
	cs.OracleLastSwapTime = cs.Timestamp
	cs.oracleEvolved = true
}

func swapInChain(swap0To1 bool, amountIn *big.Int, colRes *CollateralReserves, debtRes *DebtReserves,
	limits *DexLimits, inDecimals, outDecimals int64, centerPrice *big.Int, syncTime int64,
	feeFactor, revenueCut *big.Int, cs **ChainState, view *chainView) (uint256.Int, error) {
	var amtIn, feeF, revCut, centerU uint256.Int
	if amountIn == nil || amountIn.Sign() < 0 || amtIn.SetFromBig(amountIn) ||
		feeFactor == nil || feeF.SetFromBig(feeFactor) || revenueCut == nil || revCut.SetFromBig(revenueCut) ||
		centerPrice == nil || centerU.SetFromBig(centerPrice) {
		return uint256.Int{}, ErrReservesMathPanic
	}
	t := toAdjustU(&amtIn, inDecimals)
	if t.Cmp(&fu1e6) < 0 || amtIn.Cmp(&fu100) < 0 || t.Cmp(&uX96) > 0 || amtIn.Cmp(&uX128) > 0 {
		return uint256.Int{}, ErrAmountInTooSmall
	}

	colReserves, debtReserves, currentLimits := *colRes, *debtRes, *limits
	var colIInB, colIOutB, debtIInB, debtIOutB, colRealInB, colRealOutB, debtRealInB, debtRealOutB, tokenInDebt *big.Int
	var borrowableB, withdrawableB *big.Int
	if swap0To1 {
		colIInB, colIOutB = colReserves.Token0ImaginaryReserves, colReserves.Token1ImaginaryReserves
		debtIInB, debtIOutB = debtReserves.Token0ImaginaryReserves, debtReserves.Token1ImaginaryReserves
		colRealInB, colRealOutB = colReserves.Token0RealReserves, colReserves.Token1RealReserves
		debtRealInB, debtRealOutB = debtReserves.Token0RealReserves, debtReserves.Token1RealReserves
		tokenInDebt = debtReserves.Token0Debt
		if *cs == nil {
			borrowableB = toAdjustedAmount(getExpandedLimit(syncTime, currentLimits.BorrowableToken1), outDecimals)
			withdrawableB = toAdjustedAmount(getExpandedLimit(syncTime, currentLimits.WithdrawableToken1), outDecimals)
		}
	} else {
		colIInB, colIOutB = colReserves.Token1ImaginaryReserves, colReserves.Token0ImaginaryReserves
		debtIInB, debtIOutB = debtReserves.Token1ImaginaryReserves, debtReserves.Token0ImaginaryReserves
		colRealInB, colRealOutB = colReserves.Token1RealReserves, colReserves.Token0RealReserves
		debtRealInB, debtRealOutB = debtReserves.Token1RealReserves, debtReserves.Token0RealReserves
		tokenInDebt = debtReserves.Token1Debt
		if *cs == nil {
			borrowableB = toAdjustedAmount(getExpandedLimit(syncTime, currentLimits.BorrowableToken0), outDecimals)
			withdrawableB = toAdjustedAmount(getExpandedLimit(syncTime, currentLimits.WithdrawableToken0), outDecimals)
		}
	}

	var colIIn, colIOut, debtIIn, debtIOut, colRealIn, colRealOut, debtRealIn, debtRealOut uint256.Int
	if uSet(&colIIn, colIInB) || uSet(&colIOut, colIOutB) || uSet(&debtIIn, debtIInB) || uSet(&debtIOut, debtIOutB) ||
		uSet(&colRealIn, colRealInB) || uSet(&colRealOut, colRealOutB) || uSet(&debtRealIn, debtRealInB) || uSet(&debtRealOut, debtRealOutB) {
		return uint256.Int{}, ErrReservesMathPanic
	}

	colEnabled, debtEnabled := true, true
	if *cs != nil {
		colEnabled, debtEnabled = (*cs).ColEnabled, (*cs).DebtEnabled
	}
	if !colEnabled {
		colIIn.Clear()
		colIOut.Clear()
		colRealIn.Clear()
		colRealOut.Clear()
	}
	if !debtEnabled {
		debtIIn.Clear()
		debtIOut.Clear()
		debtRealIn.Clear()
		debtRealOut.Clear()
	}

	// 50% cap on the combined imaginary input reserves (main.sol L197-200), before routing.
	var half uint256.Int
	half.Add(&colIIn, &debtIIn)
	half.Rsh(&half, 1)
	if t.Cmp(&half) > 0 {
		return uint256.Int{}, ErrSwapInLimitingAmounts
	}

	var colAmt, debtAmt uint256.Int
	switch {
	case colEnabled && debtEnabled:
		a, neg, ok := swapRoutingInU(&t, &colIOut, &colIIn, &debtIOut, &debtIIn)
		if !ok {
			return uint256.Int{}, ErrReservesMathPanic
		}
		switch {
		case neg || a.IsZero():
			debtAmt = t
		case a.Cmp(&t) >= 0:
			colAmt = t
		default:
			colAmt = a
			debtAmt.Sub(&t, &a)
		}
	case debtEnabled:
		debtAmt = t
	case colEnabled:
		colAmt = t
	default:
		return uint256.Int{}, errors.New("no pools are enabled")
	}

	var outCol, outDebt uint256.Int
	if colAmt.Sign() > 0 {
		f := feeMulU(&colAmt, &feeF)
		o, ok := getAmountOutU(&f, &colIIn, &colIOut)
		if !ok {
			return uint256.Int{}, ErrReservesMathPanic
		}
		outCol = o
	}
	if debtAmt.Sign() > 0 {
		f := feeMulU(&debtAmt, &feeF)
		o, ok := getAmountOutU(&f, &debtIIn, &debtIOut)
		if !ok {
			return uint256.Int{}, ErrReservesMathPanic
		}
		outDebt = o
	}

	var depositScaled, paybackScaled uint256.Int
	big256.MulDivDown(&depositScaled, &colAmt, &revCut, &fu1e8)
	big256.MulDivDown(&paybackScaled, &debtAmt, &revCut, &fu1e8)

	depositNative := fromAdjustU(&depositScaled, inDecimals)
	paybackNative := fromAdjustU(&paybackScaled, inDecimals)
	outColNative := fromAdjustU(&outCol, outDecimals)
	outDebtNative := fromAdjustU(&outDebt, outDecimals)

	// Liquidity operate(tokenIn) payback underflow (Panic 0x11). With ChainState the exact check
	// happens inside evolve (raw position subtraction at the operate exchange price).
	if debtAmt.Sign() > 0 && *cs == nil && tokenInDebt != nil {
		var tid uint256.Int
		if uSet(&tid, tokenInDebt) {
			return uint256.Int{}, ErrReservesMathPanic
		}
		if paybackScaled.Cmp(&tid) > 0 {
			return uint256.Int{}, ErrPaybackExceedsDebt
		}
	}

	if outCol.Cmp(&colRealOut) > 0 || outDebt.Cmp(&debtRealOut) > 0 {
		return uint256.Int{}, ErrInsufficientReserve
	}

	// per-leg TokenReservesTooLow check uses the FULL (pre-revenueCut) input (main.sol L254-287).
	if colAmt.Sign() > 0 && !verifyReservesU(swap0To1, &colRealIn, &colRealOut, &colAmt, &outCol, &centerU) {
		return uint256.Int{}, ErrVerifyReservesRatiosInvalid
	}
	if debtAmt.Sign() > 0 && !verifyReservesU(swap0To1, &debtRealIn, &debtRealOut, &debtAmt, &outDebt, &centerU) {
		return uint256.Int{}, ErrVerifyReservesRatiosInvalid
	}

	newPrice, err := checkSwapPriceU(swap0To1, &colIIn, &colIOut, &debtIIn, &debtIOut,
		&depositScaled, &paybackScaled, &outCol, &outDebt, *cs, &centerU)
	if err != nil {
		return uint256.Int{}, err
	}

	// Liquidity operate(tokenOut): withdraw then borrow limits. With ChainState the exact user-limit
	// and utilization checks happen inside evolve, in chain order.
	if *cs == nil {
		var borrowable, withdrawable uint256.Int
		if uSet(&borrowable, borrowableB) || uSet(&withdrawable, withdrawableB) {
			return uint256.Int{}, ErrReservesMathPanic
		}
		if outCol.Cmp(&withdrawable) > 0 {
			return uint256.Int{}, ErrInsufficientWithdrawable
		}
		if outDebt.Cmp(&borrowable) > 0 {
			return uint256.Int{}, ErrInsufficientBorrowable
		}
	}

	var amountOutU uint256.Int
	amountOutU.Add(&outColNative, &outDebtNative)
	if amountOutU.IsZero() {
		return uint256.Int{}, ErrInvalidAmountOut
	}

	// ---- reserve / limit evolution (copy-on-write) ----
	if *cs != nil {
		next, err := (*cs).evolveWithView(view, swap0To1, amountIn, depositNative.ToBig(), paybackNative.ToBig(),
			outColNative.ToBig(), outDebtNative.ToBig())
		if err != nil {
			return uint256.Int{}, err
		}
		if next.OracleLastPrice != nil {
			evolveOracleU(next, &newPrice, &centerU)
		}
		// Only the evolved ChainState is carried; the sqrt-heavy reserve derivation and limit
		// expansion are deferred to UpdateBalance (quotes vastly outnumber state updates).
		*cs = next
	} else {
		*colRes = colReserves.Clone()
		*debtRes = debtReserves.Clone()
		applyLegacyDelta(swap0To1, depositScaled.ToBig(), paybackScaled.ToBig(), outCol.ToBig(), outDebt.ToBig(), colRes, debtRes)

		if swap0To1 {
			limits.WithdrawableToken1 = currentLimits.WithdrawableToken1.Clone()
			limits.BorrowableToken1 = currentLimits.BorrowableToken1.Clone()
		} else {
			limits.WithdrawableToken0 = currentLimits.WithdrawableToken0.Clone()
			limits.BorrowableToken0 = currentLimits.BorrowableToken0.Clone()
		}
		if swap0To1 {
			subLimit(&limits.WithdrawableToken1, outColNative.ToBig())
			subLimit(&limits.BorrowableToken1, outDebtNative.ToBig())
		} else {
			subLimit(&limits.WithdrawableToken0, outColNative.ToBig())
			subLimit(&limits.BorrowableToken0, outDebtNative.ToBig())
		}
	}

	return amountOutU, nil
}
