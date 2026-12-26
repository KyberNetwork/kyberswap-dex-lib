package stableng

import (
	"fmt"
	"time"

	"github.com/KyberNetwork/blockchain-toolkit/number"
	"github.com/holiman/uint256"
	"github.com/pkg/errors"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/curve/shared"
)

func XpMem(
	rates []uint256.Int,
	balances []uint256.Int,
) []uint256.Int {
	// try to put `result` in caller's stack (this func will be inlined)
	var result [shared.MaxTokenCount]uint256.Int
	count := xpMem_inplace(rates, balances, result[:])
	return result[:count]
}

func xpMem_inplace(
	rates []uint256.Int,
	balances []uint256.Int,
	xp []uint256.Int,
) int {
	numTokens := len(rates)
	for i := range numTokens {
		xp[i].Div(number.SafeMul(&rates[i], &balances[i]), Precision)
	}
	return numTokens
}

func (t *PoolSimulator) unixNow() int64 {
	if t.now != nil {
		return t.now()
	}
	return time.Now().Unix()
}

func (t *PoolSimulator) _A() *uint256.Int {
	var t1 = t.Extra.FutureATime
	var a1 = t.Extra.FutureA
	var now = t.unixNow()
	if t1 > now {
		var t0 = t.Extra.InitialATime
		var a0 = t.Extra.InitialA
		if a1.Cmp(a0) > 0 {
			return number.Add(
				a0,
				number.Div(
					number.Mul(
						number.Sub(a1, a0),
						number.SetUint64(uint64(now-t0)),
					),
					number.SetUint64(uint64(t1-t0)),
				),
			)
		} else {
			return number.Sub(
				a0,
				number.Div(
					number.Mul(
						number.Sub(a0, a1),
						number.SetUint64(uint64(now-t0)),
					),
					number.SetUint64(uint64(t1-t0)),
				),
			)
		}
	}
	return a1
}

// dCache holds D for xp at amp, or the error solving for it. Every quote solves for D first, and D
// only changes with the reserves (or rates, or A), so it is solved once per pool state instead of
// once per quote. Caching the error matters as much: many pools are drained and fail every quote.
type dCache struct {
	ok  bool
	xp  [shared.MaxTokenCount]uint256.Int
	amp uint256.Int
	d   uint256.Int
	err error
}

// cacheD caches D for the current reserves. Call it whenever they change. It caches nothing while A
// is ramping, since A then changes with time.
func (t *PoolSimulator) cacheD() {
	c := &t.dCache
	c.ok = false
	if t.Extra.FutureA == nil || t.Extra.FutureATime > t.unixNow() {
		return
	}
	xp := XpMem(t.Extra.RateMultipliers, t.Reserves)
	c.err = t.getD(xp, t.Extra.FutureA, &c.d)
	copy(c.xp[:], xp)
	c.amp.Set(t.Extra.FutureA)
	c.ok = true
}

// cachedD returns D of xp at the current A, or the error solving for it, when cached, and (nil, nil)
// when not. It checks xp rather than trusting every reserve change to call cacheD: stable-meta-ng
// writes the reserves directly.
func (t *PoolSimulator) cachedD(xp []uint256.Int) (*uint256.Int, error) {
	c := &t.dCache
	if !c.ok || t.Extra.FutureA == nil || t.Extra.FutureATime > t.unixNow() || !c.amp.Eq(t.Extra.FutureA) {
		return nil, nil
	}
	for i := range xp {
		if !c.xp[i].Eq(&xp[i]) {
			return nil, nil
		}
	}
	if c.err != nil {
		return nil, c.err
	}
	return &c.d, nil
}

// currentD sets D to D of xp at amp, taken from the cache when it holds both. Use it for the current reserves' xp
// (D0 of the liquidity functions, virtual price); trial balances or another amp only miss the cache.
func (t *PoolSimulator) currentD(xp []uint256.Int, amp *uint256.Int, D *uint256.Int) error {
	if amp != nil && amp.Eq(&t.dCache.amp) {
		if d, err := t.cachedD(xp); err != nil {
			return err
		} else if d != nil {
			D.Set(d)
			return nil
		}
	}
	return t.getD(xp, amp, D)
}

// D invariant calculation in non-overflowing integer operations iteratively
// - `D`: output
func (t *PoolSimulator) getD(xp []uint256.Int, amp *uint256.Int, D *uint256.Int) error {
	var S uint256.Int

	for i := range xp {
		if xp[i].IsZero() {
			return ErrZero
		}
		S.Add(&S, &xp[i])
	}

	if S.IsZero() {
		D.Clear()
		return nil
	}

	D.Set(&S)

	var Ann uint256.Int
	Ann.Mul(amp, &t.NumTokensU256)

	var temp1, temp2, temp3, D_P, Dprev, nCoinsN uint256.Int

	// N_COINS ^ N_COINS, matches Vyper's pow_mod256(N_COINS, N_COINS)
	nCoinsN.Exp(&t.NumTokensU256, &t.NumTokensU256)

	var nCoinsPlus1 uint256.Int
	nCoinsPlus1.AddUint64(&t.NumTokensU256, 1)

	for range 255 {
		Dprev.Set(D)

		// Match Vyper exactly:
		//   for x in _xp: D_P = D_P * D / x
		//   D_P /= N_COINS ** N_COINS
		// If D_P * D overflows uint256, pool state is degenerate (on-chain also reverts).
		D_P.Set(D)
		for j := range xp {
			if _, overflow := D_P.MulOverflow(&D_P, D); overflow {
				return ErrDDoesNotConverge
			}
			D_P.Div(&D_P, &xp[j])
		}
		D_P.Div(&D_P, &nCoinsN)

		// (Ann * S / A_PRECISION + D_P * N_COINS) * D
		temp1.Mul(&Ann, &S)
		temp1.Div(&temp1, t.StaticExtra.APrecision)

		temp2.Mul(&D_P, &t.NumTokensU256)

		temp1.Add(&temp1, &temp2)
		temp1.Mul(&temp1, D)

		// (Ann - A_PRECISION) * D / A_PRECISION + (N_COINS + 1) * D_P
		temp2.Sub(&Ann, t.StaticExtra.APrecision)
		temp2.Mul(&temp2, D)
		temp2.Div(&temp2, t.StaticExtra.APrecision)

		// (N_COINS + 1) * D_P
		temp3.Mul(&nCoinsPlus1, &D_P)
		temp2.Add(&temp2, &temp3)

		D.Div(&temp1, &temp2)

		if number.WithinDelta(D, &Dprev, 1) {
			return nil
		}
	}

	return ErrDDoesNotConverge
}

// Calculate x[j] if one makes x[i] = x
// - `dCached`: if `D` has been calculated before the reuse it here (use nil if not available)
// - `y`: output x[j]
func (t *PoolSimulator) GetY(
	tokenIndexFrom int,
	tokenIndexTo int,
	x *uint256.Int,
	xp []uint256.Int,
	dCached *uint256.Int,
	y *uint256.Int,
) error {
	return t.getY(t._A(), tokenIndexFrom, tokenIndexTo, x, xp, dCached, y)
}

// getY is GetY at A a (t._A()).
func (t *PoolSimulator) getY(
	a *uint256.Int,
	tokenIndexFrom int,
	tokenIndexTo int,
	x *uint256.Int,
	xp []uint256.Int,
	dCached *uint256.Int,
	y *uint256.Int,
) error {
	if tokenIndexFrom == tokenIndexTo {
		return ErrTokenFromEqualsTokenTo
	}
	if tokenIndexFrom >= t.NumTokens && tokenIndexTo >= t.NumTokens {
		return ErrTokenIndexesOutOfRange
	}

	if a == nil {
		return ErrInvalidAValue
	}

	var d uint256.Int
	if dCached != nil {
		d.Set(dCached)
	} else {
		err := t.getD(xp, a, &d)
		if err != nil {
			return err
		}
	}
	var c = number.Set(&d)
	var Ann = number.Mul(a, &t.NumTokensU256)
	var _x, s uint256.Int
	s.Clear()
	for i := 0; i < t.NumTokens; i++ {
		if i == tokenIndexFrom {
			_x.Set(x)
		} else if i != tokenIndexTo {
			_x.Set(&xp[i])
		} else {
			continue
		}
		if _x.IsZero() {
			return ErrZero
		}
		s.Add(&s, &_x)
		c.Div(
			number.SafeMul(c, &d),
			number.SafeMul(&_x, &t.NumTokensU256),
		)
	}
	if Ann.IsZero() {
		return ErrZero
	}
	c.Div(
		number.SafeMul(number.SafeMul(c, &d), t.StaticExtra.APrecision),
		number.SafeMul(Ann, &t.NumTokensU256),
	)
	var b = number.SafeAdd(
		&s,
		number.Div(number.SafeMul(&d, t.StaticExtra.APrecision), Ann),
	)

	var yPrev uint256.Int
	y.Set(&d)
	for range MaxLoopLimit {
		// y_prev = y
		yPrev.Set(y)

		// y = (y*y + c) / (2 * y + b - D)
		y.Div(
			number.SafeAdd(number.SafeMul(y, y), c),
			number.SafeSub(
				number.SafeAdd(
					number.SafeAdd(y, y), // 2 * y
					b),
				&d),
		)

		// calc abs(y - y_prev) and compare against 1
		if number.WithinDelta(y, &yPrev, 1) {
			return nil
		}
	}
	return ErrAmountOutNotConverge
}

// Calculate the current output dy given input dx
func (t *PoolSimulator) GetDy(
	i int,
	j int,
	dx *uint256.Int,
	dCached *uint256.Int,
	dy *uint256.Int,
	adminFee *uint256.Int,
) error {
	var xp = XpMem(t.Extra.RateMultipliers, t.Reserves)
	// x: uint256 = xp[i] + (dx * rates[i] / PRECISION)
	var x = number.SafeAdd(&xp[i], number.Div(number.SafeMul(dx, &t.Extra.RateMultipliers[i]), Precision))

	if dCached == nil {
		var err error
		if dCached, err = t.cachedD(xp); err != nil && i != j {
			return err // GetY fails solving for D, after its index checks
		}
	}
	return t.GetDyByX(i, j, x, xp, dCached, dy, adminFee)
}

// Calculate the current output dy if already have `x` input
func (t *PoolSimulator) GetDyByX(
	i int,
	j int,
	x *uint256.Int,
	xp []uint256.Int,
	dCached *uint256.Int,
	dy *uint256.Int,
	adminFee *uint256.Int,
) error {
	return t.getDyByX(t._A(), i, j, x, xp, dCached, dy, adminFee)
}

// getDyByX is GetDyByX at A a (t._A()).
func (t *PoolSimulator) getDyByX(
	a *uint256.Int,
	i int,
	j int,
	x *uint256.Int,
	xp []uint256.Int,
	dCached *uint256.Int,
	dy *uint256.Int,
	adminFee *uint256.Int,
) error {
	// y: uint256 = self.get_y(i, j, x, xp)
	var y uint256.Int
	var err = t.getY(a, i, j, x, xp, dCached, &y)
	if err != nil {
		return err
	}
	// y == 0 ⇒ on-chain upkeep_oracles → _get_p reverts at `Dr * D / xp[j]`
	if y.IsZero() {
		return ErrPoolDrained
	}

	// dy: uint256 = _xp[j] - y - 1  # -1 just in case there were some rounding errors
	number.SafeSubZ(&xp[j], &y, dy)
	if dy.Sign() <= 0 {
		return ErrZero
	}
	dy.SubUint64(dy, 1)

	// dy_fee: uint256 = unsafe_div(
	//   dy * self._dynamic_fee(
	//      unsafe_div(_xp[i] + x, 2), unsafe_div(_xp[j] + y, 2), self.fee
	//   ),
	//   FEE_DENOMINATOR
	// )
	var dynamicFee, dyFee uint256.Int
	if err := t.DynamicFee(
		number.Div(number.SafeAdd(&xp[i], x), number.Number_2),
		number.Div(number.SafeAdd(&xp[j], &y), number.Number_2),
		t.Extra.SwapFee,
		&dynamicFee,
	); err != nil {
		return err
	}
	dyFee.Div(
		number.SafeMul(dy, &dynamicFee),
		FeeDenominator,
	)

	// # Convert all to real units
	// dy = (dy - dy_fee) * PRECISION / rates[j]
	dy.Div(number.SafeMul(number.SafeSub(dy, &dyFee), Precision), &t.Extra.RateMultipliers[j])

	adminFee.Div(
		number.SafeMul(
			number.Div(
				number.SafeMul(&dyFee, t.Extra.AdminFee),
				FeeDenominator,
			),
			Precision,
		),
		&t.Extra.RateMultipliers[j],
	)

	return nil
}

// GetDx calculates the required input dx given output dy
// https://github.com/curvefi/stableswap-ng/blob/12a0c7df1fc490ff8e5a977a0cbadf86f1351c8f/contracts/main/CurveStableSwapNGViews.vy#L44
func (t *PoolSimulator) GetDx(
	i int,
	j int,
	dy *uint256.Int,
	dCached *uint256.Int,
	dx *uint256.Int,
	adminFee *uint256.Int,
) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if recoveredError, ok := r.(error); ok {
				err = errors.Wrapf(ErrExecutionReverted, "recovered error: %v", recoveredError)
			} else {
				err = fmt.Errorf("unexpected panic: %v", r)
			}
		}
	}()

	var xp = XpMem(t.Extra.RateMultipliers, t.Reserves)

	// dy_with_fee: uint256 = dy * rates[j] / PRECISION + 1
	dyWithFee := number.Add(number.Div(number.SafeMul(dy, &t.Extra.RateMultipliers[j]), Precision), number.Number_1)

	var dynamicFee uint256.Int
	if err := t.DynamicFee(
		&xp[i],
		&xp[j],
		t.Extra.SwapFee,
		&dynamicFee,
	); err != nil {
		return err
	}

	adminFee.Set(&dynamicFee)

	// y: uint256 = xp[j] - dy_with_fee * FEE_DENOMINATOR / (FEE_DENOMINATOR - fee)
	var y uint256.Int
	y.Sub(
		&xp[j],
		number.Div(
			number.SafeMul(dyWithFee, FeeDenominator),
			number.SafeSub(FeeDenominator, &dynamicFee),
		),
	)
	// y == 0 ⇒ targets a post-state where on-chain `_get_p` reverts.
	if y.IsZero() {
		return ErrPoolDrained
	}

	if dCached == nil {
		if dCached, err = t.cachedD(xp); err != nil && i != j {
			return err // GetY fails solving for D, after its index checks
		}
	}

	// x: uint256 = self.get_y(j, i, y, xp, amp, D, N_COINS)
	var x uint256.Int
	err = t.GetY(j, i, &y, xp, dCached, &x)
	if err != nil {
		return err
	}

	// return (x - xp[i]) * PRECISION / rates[i]
	dx.Div(number.SafeMul(number.SafeSub(&x, &xp[i]), Precision), &t.Extra.RateMultipliers[i])

	return nil
}

func (t *PoolSimulator) DynamicFee(xpi *uint256.Int, xpj *uint256.Int, swapFee *uint256.Int, feeOutput *uint256.Int) error {
	_offpeg_fee_multiplier := t.Extra.OffpegFeeMultiplier
	if _offpeg_fee_multiplier == nil || _offpeg_fee_multiplier.Cmp(FeeDenominator) <= 0 {
		feeOutput.Set(swapFee)
		return nil
	}

	// xps2: uint256 = (xpi + xpj) ** 2
	sum := number.SafeAdd(xpi, xpj)
	prod := number.SafeMul(xpi, xpj)
	xps2 := number.SafeMul(sum, sum)
	// (mult - FEE_DENOMINATOR) * 4 * prod can exceed 256 bits; the chain reverts, so return ErrOverflow.
	var numerator uint256.Int
	if _, overflow := numerator.MulOverflow(number.SafeMul(number.Sub(_offpeg_fee_multiplier, FeeDenominator), number.Number_4), prod); overflow {
		return ErrOverflow
	}
	feeOutput.Div(
		number.Mul(_offpeg_fee_multiplier, swapFee),
		number.Add(
			number.Div(&numerator, xps2),
			FeeDenominator,
		),
	)
	return nil
}

// Calculate addition or reduction in token supply from a deposit or withdrawal
func (t *PoolSimulator) CalculateTokenAmountU256(
	amounts []uint256.Int,
	deposit bool,

	// output
	mintAmount *uint256.Int,
	feeAmounts []uint256.Int,
) error {
	var a = t._A()
	var d0, d1, d2 uint256.Int
	var xp = XpMem(t.Extra.RateMultipliers, t.Reserves)

	// Initial invariant
	err := t.currentD(xp, a, &d0)
	if err != nil {
		return err
	}

	var newBalances [shared.MaxTokenCount]uint256.Int
	for i := 0; i < t.NumTokens; i++ {
		if deposit {
			number.SafeAddZ(&t.Reserves[i], &amounts[i], &newBalances[i])
		} else {
			// Withdrawing more than the reserve is ErrNegativeResult, not a panic (same rule as D1 below).
			if t.Reserves[i].Lt(&amounts[i]) {
				return ErrNegativeResult
			}
			number.SafeSubZ(&t.Reserves[i], &amounts[i], &newBalances[i])
		}
	}

	// Invariant after change
	xp = XpMem(t.Extra.RateMultipliers, newBalances[:t.NumTokens])
	err = t.getD(xp, a, &d1)
	if err != nil {
		return err
	}

	// We need to recalculate the invariant accounting for fees
	// to calculate fair user's share
	var totalSupply = &t.LpSupply
	if !totalSupply.IsZero() {
		// Only account for fees if we are not the first to deposit
		var baseFee = number.Div(
			number.Mul(t.Extra.SwapFee, &t.NumTokensU256),
			uint256.NewInt(4*uint64(t.NumTokens-1)),
		)
		var _dynamic_fee_i, difference, xs, ys uint256.Int
		// ys: uint256 = (D0 + D1) / N_COINS
		ys.Div(number.SafeAdd(&d0, &d1), &t.NumTokensU256)
		for i := 0; i < t.NumTokens; i++ {
			// ideal_balance: uint256 = D1 * old_balances[i] / D0
			ideal_balance := number.Div(number.SafeMul(&d1, &t.Reserves[i]), &d0)
			if ideal_balance.Cmp(&newBalances[i]) > 0 {
				difference.Sub(ideal_balance, &newBalances[i])
			} else {
				difference.Sub(&newBalances[i], ideal_balance)
			}

			// xs = old_balances[i] + new_balance
			number.SafeAddZ(&t.Reserves[i], &newBalances[i], &xs)

			// this line is from `add_liquidity` method, the `calc_token_amount` method doesn't have it (might be a bug)
			// xs = unsafe_div(rates[i] * (old_balances[i] + new_balance), PRECISION)
			xs.Div(number.SafeMul(&t.Extra.RateMultipliers[i], &xs), Precision)

			// _dynamic_fee_i = self._dynamic_fee(xs, ys, base_fee, fee_multiplier)
			if err := t.DynamicFee(&xs, &ys, baseFee, &_dynamic_fee_i); err != nil {
				return err
			}

			// new_balances[i] -= _dynamic_fee_i * difference / FEE_DENOMINATOR
			fee := number.Div(number.SafeMul(&_dynamic_fee_i, &difference), FeeDenominator)
			// A fee larger than the new balance is ErrNegativeResult, not a panic (same rule as the withdraw check).
			if newBalances[i].Lt(fee) {
				return ErrNegativeResult
			}
			number.SafeSubZ(&newBalances[i], fee, &newBalances[i])

			// record fee so we can update balance later
			// self.admin_balances[i] += unsafe_div(fees[i] * admin_fee, FEE_DENOMINATOR)
			feeAmounts[i].Div(number.SafeMul(fee, t.Extra.AdminFee), FeeDenominator)
		}

		for i := 0; i < t.NumTokens; i++ {
			// xp[idx] = rates[idx] * new_balances[idx] / PRECISION
			xp[i].Div(number.SafeMul(&t.Extra.RateMultipliers[i], &newBalances[i]), Precision)
		}
		// D2 = self.get_D(xp, amp, N_COINS)
		err = t.getD(xp, a, &d2)
		if err != nil {
			return err
		}
	} else {
		// Take the dust if there was any
		mintAmount.Set(&d1)
		return nil
	}

	var diff uint256.Int
	if deposit {
		number.SafeSubZ(&d2, &d0, &diff)
	} else {
		number.SafeSubZ(&d0, &d2, &diff)
	}
	// return diff * total_supply / D0
	mintAmount.Div(number.Mul(&diff, totalSupply), &d0)
	return nil
}

func (t *PoolSimulator) CalculateWithdrawOneCoinU256(tokenAmount *uint256.Int, i int, dy *uint256.Int, dyFee *uint256.Int) error {
	var amp = t._A()
	var xp = XpMem(t.Extra.RateMultipliers, t.Reserves)

	// First, need to calculate
	// * Get current D
	// * Solve Eqn against y_i for D - _token_amount
	var D0, D1, newY, newYD uint256.Int
	err := t.currentD(xp, amp, &D0)
	if err != nil {
		return err
	}
	var totalSupply = &t.LpSupply
	// D1: uint256 = D0 - _burn_amount * D0 / total_supply
	// A negative D1 is ErrNegativeResult (decision D): legacy computed it in signed math, uint256 cannot hold it.
	var burnD0 uint256.Int
	burnD0.Div(number.SafeMul(tokenAmount, &D0), totalSupply)
	if D0.Lt(&burnD0) {
		return ErrNegativeResult
	}
	number.SafeSubZ(&D0, &burnD0, &D1)
	err = t.getYD(amp, i, xp, &D1, &newY)
	if err != nil {
		return err
	}

	var baseFee = number.Div(
		number.Mul(t.Extra.SwapFee, &t.NumTokensU256),
		number.Mul(number.Number_4, uint256.NewInt(uint64(t.NumTokens-1))),
	)
	var xpReduced [shared.MaxTokenCount]uint256.Int
	// ys: uint256 = unsafe_div((D0 + D1), unsafe_mul(2, N_COINS))
	var ys = number.Div(number.SafeAdd(&D0, &D1), uint256.NewInt(uint64(t.NumTokens*2)))

	var dxExpected, xavg, dynamicFee uint256.Int
	for j := 0; j < t.NumTokens; j += 1 {
		if j == i {
			// dx_expected = xp_j * D1 / D0 - new_y
			number.SafeSubZ(number.Div(number.SafeMul(&xp[j], &D1), &D0), &newY, &dxExpected)
			// xavg = unsafe_div((xp_j + new_y), 2)
			xavg.Div(number.SafeAdd(&xp[j], &newY), number.Number_2)
		} else {
			// dx_expected = xp_j - xp_j * D1 / D0
			number.SafeSubZ(&xp[j], number.Div(number.SafeMul(&xp[j], &D1), &D0), &dxExpected)
			// xavg = xp_j
			xavg.Set(&xp[j])
		}

		// dynamic_fee = self._dynamic_fee(xavg, ys, base_fee)
		if err := t.DynamicFee(&xavg, ys, baseFee, &dynamicFee); err != nil {
			return err
		}

		// xp_reduced[j] = xp_j - unsafe_div(dynamic_fee * dx_expected, FEE_DENOMINATOR)
		number.SafeSubZ(&xp[j], number.Div(number.SafeMul(&dynamicFee, &dxExpected), FeeDenominator), &xpReduced[j])
	}

	// dy: uint256 = xp_reduced[i] - self.get_y_D(amp, i, xp_reduced, D1)
	err = t.getYD(amp, i, xpReduced[:t.NumTokens], &D1, &newYD)
	if err != nil {
		return err
	}
	number.SafeSubZ(&xpReduced[i], &newYD, dy)

	// dy_0: uint256 = (xp[i] - new_y) * PRECISION / rates[i]  # w/o fees
	var dy0 = number.Div(number.SafeMul(number.SafeSub(&xp[i], &newY), Precision), &t.Extra.RateMultipliers[i])
	if dy.Sign() <= 0 {
		return ErrZero
	}
	// dy = unsafe_div((dy - 1) * PRECISION, rates[i])  # Withdraw less to account for rounding errors
	dy.Div(number.SafeMul(number.SafeSub(dy, number.Number_1), Precision), &t.Extra.RateMultipliers[i])

	number.SafeSubZ(dy0, dy, dyFee)

	return nil
}

// Calculate x[i] if one reduces D from being calculated for xp to D
func (t *PoolSimulator) getYD(
	a *uint256.Int,
	tokenIndex int,
	xp []uint256.Int,
	d *uint256.Int,
	// output
	y *uint256.Int,
) error {
	if tokenIndex >= t.NumTokens {
		return ErrTokenIndexesOutOfRange
	}
	var c, s uint256.Int
	c.Set(d)
	s.Clear()
	var nA = number.Mul(a, &t.NumTokensU256)
	for i := 0; i < t.NumTokens; i++ {
		if i != tokenIndex {
			number.SafeAddZ(&s, &xp[i], &s)
			c.Div(
				number.SafeMul(&c, d),
				number.SafeMul(&xp[i], &t.NumTokensU256),
			)
		}
	}
	if nA.IsZero() {
		return ErrZero
	}
	c.Div(
		number.SafeMul(number.SafeMul(&c, d), t.StaticExtra.APrecision),
		number.SafeMul(nA, &t.NumTokensU256),
	)
	var b = number.SafeAdd(
		&s,
		number.Div(number.SafeMul(d, t.StaticExtra.APrecision), nA),
	)
	var yPrev uint256.Int
	y.Set(d)
	for range MaxLoopLimit {
		yPrev.Set(y)
		// y = (y*y + c) / (2 * y + b - D)
		y.Div(
			number.SafeAdd(
				number.SafeMul(y, y),
				&c,
			),
			number.SafeSub(
				number.SafeAdd(
					number.SafeAdd(y, y),
					b,
				),
				d,
			),
		)
		if number.WithinDelta(y, &yPrev, 1) {
			return nil
		}
	}
	return ErrAmountOutNotConverge
}

func (t *PoolSimulator) ApplyRemoveLiquidityOneCoinU256(i int, tokenAmount, dy, dyFee *uint256.Int) error {
	number.SafeSubZ(
		&t.Reserves[i],
		number.SafeAdd(dy, number.Div(number.SafeMul(dyFee, t.Extra.AdminFee), FeeDenominator)),
		&t.Reserves[i])
	t.LpSupply.Sub(&t.LpSupply, tokenAmount)
	t.cacheD()
	return nil
}

func (t *PoolSimulator) ApplyAddLiquidity(amounts, feeAmounts []uint256.Int, mintAmount *uint256.Int) error {
	for i := 0; i < t.NumTokens; i++ {
		number.SafeAddZ(&t.Reserves[i], &amounts[i], &t.Reserves[i])
		number.SafeSubZ(&t.Reserves[i], &feeAmounts[i], &t.Reserves[i])
	}

	t.LpSupply.Add(&t.LpSupply, mintAmount)
	t.cacheD()

	return nil
}

func (t *PoolSimulator) GetVirtualPriceU256(vPrice *uint256.Int, D *uint256.Int) error {
	var xp = XpMem(t.Extra.RateMultipliers, t.Reserves)
	var A = t._A()
	var err = t.currentD(xp, A, D)
	if err != nil {
		return err
	}
	if t.LpSupply.IsZero() {
		return ErrZero
	}
	vPrice.Div(number.Mul(D, Precision), &t.LpSupply)
	return nil
}
