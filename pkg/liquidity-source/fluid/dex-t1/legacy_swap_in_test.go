package dexT1

// Legacy big.Int swap-in core, kept ONLY as test support: pool_simulator_test.go pins the original
// pricing behaviour against it and routing256_test.go checks the uint256 routing port. Production
// exact-in never reaches it: CalcAmountOut always calls swapInChain, and snapshots without a
// ChainState take swapInChain's own *cs == nil branch (legacy limit checks + applyLegacyDelta),
// not this code. Exact-out (CalcAmountIn) uses swapOutAdjusted, which stays in pool_simulator.go.

import (
	"errors"
	"math/big"

	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/bignumber"
)

func getAmountOut(amountIn *big.Int, iReserveIn *big.Int, iReserveOut *big.Int) *big.Int {
	numerator := new(big.Int).Mul(amountIn, iReserveOut)
	denominator := new(big.Int).Add(iReserveIn, amountIn)
	return numerator.Div(numerator, denominator)
}

// swapRoutingInBig is the unbounded big.Int routing reference the uint256 port is checked against.
func swapRoutingInBig(t *big.Int, x *big.Int, y *big.Int, x2 *big.Int, y2 *big.Int) *big.Int {
	var xyRoot, x2y2Root big.Int
	xyRoot.Mul(x, y).Mul(&xyRoot, bI1e18).Sqrt(&xyRoot)
	x2y2Root.Mul(x2, y2).Mul(&x2y2Root, bI1e18).Sqrt(&x2y2Root)

	var tmp big.Int
	numerator := new(big.Int)
	numerator.Mul(y2, &xyRoot).Add(numerator, tmp.Mul(t, &xyRoot)).Sub(numerator, tmp.Mul(y, &x2y2Root))
	denominator := tmp.Add(&xyRoot, &x2y2Root)
	return numerator.Div(numerator, denominator)
}

// swapRoutingIn returns how much of a swap routes through the collateral pool; a < 0 means all
// debt, a >= t means all collateral.
func swapRoutingIn(t *big.Int, x *big.Int, y *big.Int, x2 *big.Int, y2 *big.Int) *big.Int {
	if a, ok := swapRoutingIn256(t, x, y, x2, y2); ok {
		return a
	}
	return swapRoutingInBig(t, x, y, x2, y2)
}

// swapRoutingIn256 is swapRoutingInBig in uint256. It reports false when an input is negative or a
// product overflows 256 bits, and the caller then uses the unbounded big.Int version.
func swapRoutingIn256(t, x, y, x2, y2 *big.Int) (*big.Int, bool) {
	var ut, ux, uy, ux2, uy2 uint256.Int
	if t.Sign() < 0 || x.Sign() < 0 || y.Sign() < 0 || x2.Sign() < 0 || y2.Sign() < 0 ||
		ut.SetFromBig(t) || ux.SetFromBig(x) || uy.SetFromBig(y) || ux2.SetFromBig(x2) || uy2.SetFromBig(y2) {
		return nil, false
	}
	var xyRoot, x2y2Root, tmp, pos, neg uint256.Int
	if _, o := xyRoot.MulOverflow(&ux, &uy); o {
		return nil, false
	} else if _, o = xyRoot.MulOverflow(&xyRoot, u1e18); o {
		return nil, false
	} else if _, o = x2y2Root.MulOverflow(&ux2, &uy2); o {
		return nil, false
	} else if _, o = x2y2Root.MulOverflow(&x2y2Root, u1e18); o {
		return nil, false
	}
	xyRoot.Sqrt(&xyRoot)
	x2y2Root.Sqrt(&x2y2Root)
	// numerator = y2*xyRoot + t*xyRoot - y*x2y2Root, kept as pos - neg
	if _, o := pos.MulOverflow(&uy2, &xyRoot); o {
		return nil, false
	} else if _, o = tmp.MulOverflow(&ut, &xyRoot); o {
		return nil, false
	} else if _, o = pos.AddOverflow(&pos, &tmp); o {
		return nil, false
	} else if _, o = neg.MulOverflow(&uy, &x2y2Root); o {
		return nil, false
	}
	tmp.Add(&xyRoot, &x2y2Root) // denominator, at most 2^129
	if tmp.IsZero() {
		return nil, false
	}
	if pos.Cmp(&neg) >= 0 {
		pos.Sub(&pos, &neg)
		return pos.Div(&pos, &tmp).ToBig(), true
	}
	// big.Int.Div floors toward -inf for a positive divisor: -ceil(|numerator| / denominator)
	neg.Sub(&neg, &pos)
	var rem uint256.Int
	neg.DivMod(&neg, &tmp, &rem)
	if !rem.IsZero() {
		neg.AddUint64(&neg, 1)
	}
	r := neg.ToBig()
	return r.Neg(r), true
}

func swapInAdjusted(swap0To1 bool, amountToSwap *big.Int, colReserves CollateralReserves, debtReserves DebtReserves,
	inDecimals, outDecimals int64, currentLimits DexLimits, centerPrice *big.Int, syncTime int64) (*big.Int, error) {
	return swapInAdjustedCore(swap0To1, amountToSwap, &colReserves, &debtReserves, inDecimals, outDecimals,
		&currentLimits, centerPrice, syncTime, false)
}

// swapInAdjustedCore updates the pointed reserves and limits. With cow it first replaces the parts it
// updates by clones, leaving the pointees untouched; otherwise it updates them in place.
func swapInAdjustedCore(swap0To1 bool, amountToSwap *big.Int, colRes *CollateralReserves, debtRes *DebtReserves,
	_, outDecimals int64, limits *DexLimits, centerPrice *big.Int, syncTime int64, cow bool) (*big.Int, error) {
	colReserves, debtReserves, currentLimits := *colRes, *debtRes, *limits
	var (
		colIReserveIn, colIReserveOut, debtIReserveIn, debtIReserveOut *big.Int
		colReserveIn, colReserveOut, debtReserveIn, debtReserveOut     *big.Int
		borrowable, withdrawable                                       *big.Int
	)

	if swap0To1 {
		colReserveIn = colReserves.Token0RealReserves
		colReserveOut = colReserves.Token1RealReserves
		colIReserveIn = colReserves.Token0ImaginaryReserves
		colIReserveOut = colReserves.Token1ImaginaryReserves
		debtReserveIn = debtReserves.Token0RealReserves
		debtReserveOut = debtReserves.Token1RealReserves
		debtIReserveIn = debtReserves.Token0ImaginaryReserves
		debtIReserveOut = debtReserves.Token1ImaginaryReserves
		borrowable = getExpandedLimit(syncTime, currentLimits.BorrowableToken1)
		withdrawable = getExpandedLimit(syncTime, currentLimits.WithdrawableToken1)
	} else {
		colReserveIn = colReserves.Token1RealReserves
		colReserveOut = colReserves.Token0RealReserves
		colIReserveIn = colReserves.Token1ImaginaryReserves
		colIReserveOut = colReserves.Token0ImaginaryReserves
		debtReserveIn = debtReserves.Token1RealReserves
		debtReserveOut = debtReserves.Token0RealReserves
		debtIReserveIn = debtReserves.Token1ImaginaryReserves
		debtIReserveOut = debtReserves.Token0ImaginaryReserves
		borrowable = getExpandedLimit(syncTime, currentLimits.BorrowableToken0)
		withdrawable = getExpandedLimit(syncTime, currentLimits.WithdrawableToken0)
	}

	// bring borrowable and withdrawable from token decimals to 1e12 decimals, same as amounts
	borrowable = toAdjustedAmount(borrowable, outDecimals)
	withdrawable = toAdjustedAmount(withdrawable, outDecimals)

	// Check if all reserves of collateral pool are greater than 0
	colPoolEnabled := colReserves.Token0RealReserves.Sign() > 0 &&
		colReserves.Token1RealReserves.Sign() > 0 &&
		colReserves.Token0ImaginaryReserves.Sign() > 0 &&
		colReserves.Token1ImaginaryReserves.Sign() > 0

	// Check if all reserves of debt pool are greater than 0
	debtPoolEnabled := debtReserves.Token0RealReserves.Sign() > 0 &&
		debtReserves.Token1RealReserves.Sign() > 0 &&
		debtReserves.Token0ImaginaryReserves.Sign() > 0 &&
		debtReserves.Token1ImaginaryReserves.Sign() > 0

	var a *big.Int
	if colPoolEnabled && debtPoolEnabled {
		a = swapRoutingIn(amountToSwap, colIReserveOut, colIReserveIn, debtIReserveOut, debtIReserveIn)
	} else if debtPoolEnabled {
		a = big.NewInt(-1) // Route from debt pool
	} else if colPoolEnabled {
		a = new(big.Int).Add(amountToSwap, bignumber.One) // Route from collateral pool
	} else {
		return nil, errors.New("no pools are enabled")
	}

	amountInCollateral := new(big.Int)
	amountOutCollateral := new(big.Int)
	amountInDebt := new(big.Int)
	amountOutDebt := new(big.Int)

	triggerUpdateDebtReserves := false
	triggerUpdateColReserves := false

	if a.Sign() <= 0 {
		// Entire trade routes through debt pool
		amountInDebt = amountToSwap
		amountOutDebt = getAmountOut(amountToSwap, debtIReserveIn, debtIReserveOut)

		triggerUpdateDebtReserves = true
	} else if a.Cmp(amountToSwap) >= 0 {
		// Entire trade routes through collateral pool
		amountInCollateral = amountToSwap
		amountOutCollateral = getAmountOut(amountToSwap, colIReserveIn, colIReserveOut)

		triggerUpdateColReserves = true
	} else {
		// Trade routes through both pools
		amountInDebt.Sub(amountToSwap, a)

		amountInCollateral = a
		amountOutCollateral = getAmountOut(a, colIReserveIn, colIReserveOut)
		amountInDebt.Sub(amountToSwap, a)
		amountOutDebt = getAmountOut(amountInDebt, debtIReserveIn, debtIReserveOut)

		triggerUpdateDebtReserves = true
		triggerUpdateColReserves = true
	}

	if amountOutDebt.Cmp(debtReserveOut) > 0 {
		return nil, ErrInsufficientReserve
	}

	if amountOutCollateral.Cmp(colReserveOut) > 0 {
		return nil, ErrInsufficientReserve
	}

	if amountOutDebt.Cmp(borrowable) > 0 {
		return nil, ErrInsufficientBorrowable
	}

	if amountOutCollateral.Cmp(withdrawable) > 0 {
		return nil, ErrInsufficientWithdrawable
	}

	if amountInCollateral.Sign() > 0 {
		reservesRatioValid := false
		if swap0To1 {
			reservesRatioValid = verifyToken1Reserves(new(big.Int).Add(colReserveIn, amountInCollateral),
				new(big.Int).Sub(colReserveOut, amountOutCollateral), centerPrice)
		} else {
			reservesRatioValid = verifyToken0Reserves(new(big.Int).Sub(colReserveOut, amountOutCollateral),
				new(big.Int).Add(colReserveIn, amountInCollateral), centerPrice)
		}
		if !reservesRatioValid {
			return nil, ErrVerifyReservesRatiosInvalid
		}
	}
	if amountInDebt.Sign() > 0 {
		reservesRatioValid := false
		if swap0To1 {
			reservesRatioValid = verifyToken1Reserves(new(big.Int).Add(debtReserveIn, amountInDebt),
				new(big.Int).Sub(debtReserveOut, amountOutDebt), centerPrice)
		} else {
			reservesRatioValid = verifyToken0Reserves(new(big.Int).Sub(debtReserveOut, amountOutDebt),
				new(big.Int).Add(debtReserveIn, amountInDebt), centerPrice)
		}
		if !reservesRatioValid {
			return nil, ErrVerifyReservesRatiosInvalid
		}
	}

	oldPrice, newPrice := new(big.Int), new(big.Int)
	priceDiff, maxPriceDiff := new(big.Int), new(big.Int)
	// from whatever pool higher amount of swap is routing we are taking that as final price,
	// does not matter much because both pools final price should be same
	if amountInCollateral.Cmp(amountInDebt) > 0 {
		// new pool price from col pool
		if swap0To1 {
			oldPrice.Div(oldPrice.Mul(colIReserveOut, bI1e27), colIReserveIn)
			newPrice.Div(newPrice.Mul(newPrice.Sub(colIReserveOut, amountOutCollateral), bI1e27),
				new(big.Int).Add(colIReserveIn, amountInCollateral))
		} else {
			oldPrice.Div(oldPrice.Mul(colIReserveIn, bI1e27), colIReserveOut)
			newPrice.Div(newPrice.Mul(newPrice.Add(colIReserveIn, amountInCollateral), bI1e27),
				new(big.Int).Sub(colIReserveOut, amountOutCollateral))
		}
	} else {
		// new pool price from debt pool
		if swap0To1 {
			oldPrice.Div(oldPrice.Mul(debtIReserveOut, bI1e27), debtIReserveIn)
			newPrice.Div(newPrice.Mul(newPrice.Sub(debtIReserveOut, amountOutDebt), bI1e27),
				new(big.Int).Add(debtIReserveIn, amountInDebt))
		} else {
			oldPrice.Div(oldPrice.Mul(debtIReserveIn, bI1e27), debtIReserveOut)
			newPrice.Div(newPrice.Mul(newPrice.Add(debtIReserveIn, amountInDebt), bI1e27),
				new(big.Int).Sub(debtIReserveOut, amountOutDebt))
		}
	}
	priceDiff.Abs(priceDiff.Sub(oldPrice, newPrice))
	maxPriceDiff.Div(maxPriceDiff.Mul(oldPrice, MaxPriceDiff), TwoDecimals)
	if priceDiff.Cmp(maxPriceDiff) > 0 {
		// if price diff is > 5% then swap would revert.
		return nil, ErrInsufficientMaxPrice
	}

	if triggerUpdateColReserves {
		if cow {
			*colRes = colReserves.Clone()
			if swap0To1 {
				limits.WithdrawableToken1 = currentLimits.WithdrawableToken1.Clone()
			} else {
				limits.WithdrawableToken0 = currentLimits.WithdrawableToken0.Clone()
			}
			colReserves, currentLimits = *colRes, *limits
		}
		originUpdateColReservesAndLimits(swap0To1, amountInCollateral, amountOutCollateral, colReserves, currentLimits, outDecimals)
	}

	if triggerUpdateDebtReserves {
		if cow {
			*debtRes = debtReserves.Clone()
			if swap0To1 {
				limits.BorrowableToken1 = currentLimits.BorrowableToken1.Clone()
			} else {
				limits.BorrowableToken0 = currentLimits.BorrowableToken0.Clone()
			}
			debtReserves, currentLimits = *debtRes, *limits
		}
		originUpdateDebtReservesAndLimits(swap0To1, amountInDebt, amountOutDebt, debtReserves, currentLimits, outDecimals)
	}

	return fromAdjustedAmount(amountOutCollateral.Add(amountOutCollateral, amountOutDebt), outDecimals), nil
}

// Verbatim origin/main reserve/limit update helpers: the production versions now also evolve
// Token*Debt, which origin/main did not track; the reference must not.
func originUpdateColReservesAndLimits(swap0To1 bool, amountIn, amountOut *big.Int, colReserves CollateralReserves,
	limits DexLimits, outDecimals int64) {
	unadjustedAmountOut := fromAdjustedAmount(amountOut, outDecimals)
	if swap0To1 {
		colReserves.Token0RealReserves.Add(colReserves.Token0RealReserves, amountIn)
		colReserves.Token0ImaginaryReserves.Add(colReserves.Token0ImaginaryReserves, amountIn)
		colReserves.Token1RealReserves.Sub(colReserves.Token1RealReserves, amountOut)
		colReserves.Token1ImaginaryReserves.Sub(colReserves.Token1ImaginaryReserves, amountOut)

		limits.WithdrawableToken1.Available.Sub(limits.WithdrawableToken1.Available, unadjustedAmountOut)
		limits.WithdrawableToken1.ExpandsTo.Sub(limits.WithdrawableToken1.ExpandsTo, unadjustedAmountOut)
	} else {
		colReserves.Token0RealReserves.Sub(colReserves.Token0RealReserves, amountOut)
		colReserves.Token0ImaginaryReserves.Sub(colReserves.Token0ImaginaryReserves, amountOut)
		colReserves.Token1RealReserves.Add(colReserves.Token1RealReserves, amountIn)
		colReserves.Token1ImaginaryReserves.Add(colReserves.Token1ImaginaryReserves, amountIn)

		limits.WithdrawableToken0.Available.Sub(limits.WithdrawableToken0.Available, unadjustedAmountOut)
		limits.WithdrawableToken0.ExpandsTo.Sub(limits.WithdrawableToken0.ExpandsTo, unadjustedAmountOut)
	}
}
func originUpdateDebtReservesAndLimits(swap0To1 bool, amountIn, amountOut *big.Int, debtReserves DebtReserves,
	limits DexLimits, outDecimals int64) {
	unadjustedAmountOut := fromAdjustedAmount(amountOut, outDecimals)
	if swap0To1 {
		debtReserves.Token0RealReserves.Add(debtReserves.Token0RealReserves, amountIn)
		debtReserves.Token0ImaginaryReserves.Add(debtReserves.Token0ImaginaryReserves, amountIn)
		debtReserves.Token1RealReserves.Sub(debtReserves.Token1RealReserves, amountOut)
		debtReserves.Token1ImaginaryReserves.Sub(debtReserves.Token1ImaginaryReserves, amountOut)

		// Comment Ref #4327563287
		// if expandTo for borrowable and withdrawable match, that means they are a hard limit like liquidity layer balance
		// or utilization limit. In that case, the available swap amount should increase by `amountIn` but it's not guaranteed
		// because the actual borrow limit / withdrawal limit could be the limiting factor now, which could be even
		// only +1 bigger. So not updating in amount to avoid any revert. The same applies on all other similar cases in the code
		// below. Note a swap would anyway trigger an event, so the proper limits will be fetched shortly after the swap.
		limits.BorrowableToken1.Available.Sub(limits.BorrowableToken1.Available, unadjustedAmountOut)
		limits.BorrowableToken1.ExpandsTo.Sub(limits.BorrowableToken1.ExpandsTo, unadjustedAmountOut)
	} else {
		debtReserves.Token0RealReserves.Sub(debtReserves.Token0RealReserves, amountOut)
		debtReserves.Token0ImaginaryReserves.Sub(debtReserves.Token0ImaginaryReserves, amountOut)
		debtReserves.Token1RealReserves.Add(debtReserves.Token1RealReserves, amountIn)
		debtReserves.Token1ImaginaryReserves.Add(debtReserves.Token1ImaginaryReserves, amountIn)

		limits.BorrowableToken0.Available.Sub(limits.BorrowableToken0.Available, unadjustedAmountOut)
		limits.BorrowableToken0.ExpandsTo.Sub(limits.BorrowableToken0.ExpandsTo, unadjustedAmountOut)
	}
}
