package mantisswap

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Signed intermediates (slippages, the swap fee ratio) are two's complement in a uint256, as int256 is.

var (
	maxPower = uint256.MustFromDecimal("2454971259878909886679")
	// minPowerAbs is -minPower: exp(x) is 0 below it
	minPowerAbs = uint256.MustFromDecimal("818323753292969962227")
	maxSlippage = uint256.NewInt(2e18)

	expCoefs = [...]*uint256.Int{
		uint256.MustFromHex("0xb17217f7d1cf79ab"),
		uint256.MustFromHex("0x3d7f7bff058b1d50"),
		uint256.MustFromHex("0xe35846b82505fc5"),
		uint256.MustFromHex("0x276556df749cee5"),
		uint256.MustFromHex("0x5761ff9e299cc4"),
		uint256.MustFromHex("0xa184897c363c3"),
		uint256.MustFromHex("0xffe5fe2c4586"),
		uint256.MustFromHex("0x162c0223a5c8"),
		uint256.MustFromHex("0x1b5253d395e"),
		uint256.MustFromHex("0x1e4cf5158b"),
		uint256.MustFromHex("0x1e8cac735"),
		uint256.MustFromHex("0x1c3bd650"),
		uint256.MustFromHex("0x1816193"),
		uint256.MustFromHex("0x131496"),
		uint256.MustFromHex("0xe1b7"),
		uint256.MustFromHex("0x9c7"),
	}
)

func mul(x, y *uint256.Int) (*uint256.Int, error) {
	z, overflow := new(uint256.Int).MulOverflow(x, y)
	if overflow {
		return nil, ErrMathOverflow
	}
	return z, nil
}

// sMulDiv is x*y/d rounded down, for a signed x, y >= 0 and d > 0.
func sMulDiv(x, y, d *uint256.Int) (*uint256.Int, error) {
	neg := x.Sign() < 0
	abs := new(uint256.Int).Set(x)
	if neg {
		abs.Neg(abs)
	}
	p, err := mul(abs, y)
	if err != nil || p.BitLen() > 255 {
		return nil, ErrMathOverflow
	}
	var r uint256.Int
	p.DivMod(p, d, &r)
	if neg {
		if !r.IsZero() {
			p.AddUint64(p, 1)
		}
		p.Neg(p)
	}
	return p, nil
}

// ratio is x*1e18/y.
func ratio(x, y *uint256.Int) (*uint256.Int, error) {
	if y.IsZero() {
		return nil, ErrDivByZero
	}
	z, err := mul(x, One18)
	if err != nil {
		return nil, err
	}
	return z.Div(z, y), nil
}

func GetAmountOut(
	from, to string,
	amount *uint256.Int,
	state *PoolState,
) (*uint256.Int, error) {
	if state.Paused {
		return nil, ErrPoolIsPaused
	}
	fromLp, ok := state.LPs[from]
	if !ok {
		return nil, ErrNoLp
	}
	toLp, ok := state.LPs[to]
	if !ok {
		return nil, ErrNoLp
	}

	toAmount, lpAmount, err := getSwapAmount(fromLp, toLp, amount, false, nil, nil, state)
	if err != nil {
		return nil, err
	}

	if toAmount.Sign() <= 0 { // signed: the fees can exceed the amount
		return nil, ErrZeroAmount
	}

	if err := updateAssetLiability(amount, true, new(uint256.Int), false, false, fromLp); err != nil {
		return nil, err
	}
	// treasuryFees equals 0
	if err := updateAssetLiability(toAmount, false, lpAmount, true, false, toLp); err != nil {
		return nil, err
	}

	return toAmount, nil
}

func getSwapAmount(
	fromLp, toLp *LP,
	amount *uint256.Int,
	isOneTap bool,
	fromAsset, fromLiability *uint256.Int,
	state *PoolState,
) (*uint256.Int, *uint256.Int, error) {
	if !state.SwapAllowed {
		return nil, nil, ErrSwapNotAllowed
	}
	adjustedToAmount, err := mul(amount, big256.TenPow(toLp.Decimals))
	if err != nil {
		return nil, nil, err
	}
	adjustedToAmount.Div(adjustedToAmount, big256.TenPow(fromLp.Decimals))
	if !isOneTap {
		fromAsset = fromLp.Asset
		fromLiability = fromLp.Liability
	}
	toAsset := toLp.Asset
	toLiability := toLp.Liability
	if toAsset.Lt(adjustedToAmount) {
		return nil, nil, ErrLowAsset
	}

	oldFromLR, err := ratio(fromAsset, fromLiability)
	if err != nil {
		return nil, nil, err
	}
	newFromAsset, overflow := new(uint256.Int).AddOverflow(fromAsset, amount)
	if overflow {
		return nil, nil, ErrMathOverflow
	}
	newFromLR, err := ratio(newFromAsset, fromLiability)
	if err != nil {
		return nil, nil, err
	}
	oldToLR, err := ratio(toAsset, toLiability)
	if err != nil {
		return nil, nil, err
	}
	newToLR, err := ratio(new(uint256.Int).Sub(toAsset, adjustedToAmount), toLiability) // toAsset >= adjusted
	if err != nil {
		return nil, nil, err
	}
	swapSlippageFactor, err := getSwapSlippageFactor(oldFromLR, newFromLR, oldToLR, newToLR, state)
	if err != nil {
		return nil, nil, err
	}

	toAmount, err := mul(adjustedToAmount, swapSlippageFactor)
	if err != nil {
		return nil, nil, err
	}
	toAmount.Div(toAmount, One18)

	swapFeeRatio, err := getSwapFeeRatio(One18, state)
	if err != nil {
		return nil, nil, err
	}
	feeAmount, err := sMulDiv(swapFeeRatio, toAmount, big256.TenPow(6))
	if err != nil {
		return nil, nil, err
	}

	lpAmount := new(uint256.Int)
	if !isOneTap {
		if lpAmount, err = mul(toAmount, state.LpRatio); err != nil {
			return nil, nil, err
		}
		lpAmount.Div(lpAmount, big256.TenPow(6))
	}
	toAmount.Sub(toAmount, feeAmount.Add(feeAmount, lpAmount)) // signed

	return toAmount, lpAmount, nil
}

func getSwapSlippageFactor(oldFromLR, newFromLR, oldToLR, newToLR *uint256.Int, state *PoolState) (*uint256.Int, error) {
	negativeFromSlippage := new(uint256.Int)
	negativeToSlippage := new(uint256.Int)
	basisPoint := One18
	if newFromLR.Gt(oldFromLR) {
		oldFromLRSlippage, err := GetSlippage(oldFromLR, state)
		if err != nil {
			return nil, err
		}
		newFromLRSlippage, err := GetSlippage(newFromLR, state)
		if err != nil {
			return nil, err
		}
		negativeFromSlippage, err = sMulDiv(
			new(uint256.Int).Sub(oldFromLRSlippage, newFromLRSlippage), // signed
			basisPoint,
			new(uint256.Int).Sub(newFromLR, oldFromLR), // newFromLR > oldFromLR
		)
		if err != nil {
			return nil, err
		}
	}
	if oldToLR.Gt(newToLR) {
		newToLRSlippage, err := GetSlippage(newToLR, state)
		if err != nil {
			return nil, err
		}
		oldToLRSlippage, err := GetSlippage(oldToLR, state)
		if err != nil {
			return nil, err
		}
		negativeToSlippage, err = sMulDiv(
			new(uint256.Int).Sub(newToLRSlippage, oldToLRSlippage), // signed
			basisPoint,
			new(uint256.Int).Sub(oldToLR, newToLR), // oldToLR > newToLR
		)
		if err != nil {
			return nil, err
		}
	}

	toFactorSigned := new(uint256.Int).Add(basisPoint, negativeFromSlippage)
	toFactorSigned.Sub(toFactorSigned, negativeToSlippage) // signed
	if toFactorSigned.Sign() < 0 {
		toFactorSigned.Clear()
	} else if toFactorSigned.Gt(maxSlippage) {
		toFactorSigned.Set(maxSlippage)
	}

	return toFactorSigned, nil
}

// getSwapFeeRatio is signed: it is negative when LpRatio exceeds the fee.
func getSwapFeeRatio(nlr *uint256.Int, state *PoolState) (*uint256.Int, error) {
	multiplier := big256.U1
	if nlr.Lt(uint256.NewInt(96e16)) {
		multiplier = big256.U4
	} else if nlr.Lt(One18) {
		multiplier = big256.U2
	}
	swapFee, err := mul(multiplier, state.BaseFee)
	if err != nil {
		return nil, err
	}

	return swapFee.Sub(swapFee, state.LpRatio), nil // signed
}

// GetSlippage returns the slippage at coverage ratio lr, signed.
func GetSlippage(lr *uint256.Int, state *PoolState) (*uint256.Int, error) {
	twoK, err := mul(big256.U2, state.SlippageK)
	if err != nil {
		return nil, err
	}
	// nExp is exp(sign * N * x)
	nExp := func(x *uint256.Int, f func(*uint256.Int) (*uint256.Int, error)) (*uint256.Int, error) {
		nx, err := mul(state.SlippageN, x)
		if err != nil {
			return nil, err
		}
		return f(nx)
	}

	var tmpExp1 *uint256.Int
	if !lr.Gt(state.SlippageK) {
		tmpExp, err := nExp(lr, negativeExponential)
		if err != nil {
			return nil, err
		}
		return sMulDiv(tmpExp, state.SlippageA, big256.U10)
	} else if lr.Lt(twoK) {
		tmpExp1, err = nExp(new(uint256.Int).Sub(twoK, lr), negativeExponential) // lr < 2K
	} else {
		tmpExp1, err = nExp(new(uint256.Int).Sub(lr, twoK), positiveExponential) // lr >= 2K
	}
	if err != nil {
		return nil, err
	}
	tmpExp2, err := nExp(state.SlippageK, negativeExponential)
	if err != nil {
		return nil, err
	}
	tmpExp3, err := nExp(lr, negativeExponential)
	if err != nil {
		return nil, err
	}

	// tmpExp1 - 2*(tmpExp2 - tmpExp3), signed; tmpExp1 < 2^253 (exp caps x at maxPower), the others are <= 1e18
	diff := new(uint256.Int).Sub(tmpExp2, tmpExp3)
	diff.Sub(tmpExp1, diff.Lsh(diff, 1))

	return sMulDiv(diff, state.SlippageA, big256.U10)
}

func positiveExponential(x *uint256.Int) (*uint256.Int, error) {
	x, err := mul(x, One)
	if err != nil {
		return nil, err
	}
	tmpExp, err := exp(x.Div(x, One18), false)
	if err != nil {
		return nil, err
	}
	return big256.MulDivDown(tmpExp, tmpExp, One18, One), nil
}

func negativeExponential(x *uint256.Int) (*uint256.Int, error) {
	x, err := mul(x, One)
	if err != nil {
		return nil, err
	}
	expX, err := exp(x.Div(x, One18), true)
	if err != nil {
		return nil, err
	}
	return big256.MulDivDown(expX, expX, One18, One), nil
}

// exp is e^x, or e^-x when neg, in 64.64 fixed point.
func exp(x *uint256.Int, neg bool) (*uint256.Int, error) {
	if !neg && x.Gt(maxPower) {
		return nil, ErrLargerThanMaxPower
	}
	if neg && x.Gt(minPowerAbs) {
		return new(uint256.Int), nil
	}

	var q, z uint256.Int
	q.Mul(x, One) // |x| <= maxPower: 72 + 65 bits
	q.Div(&q, Ln2)
	negative := neg && !q.IsZero()

	// the exponent is 2^(shift + z/One), with shift rounded down and z in [0, One]
	var shiftInt uint256.Int
	shiftInt.DivMod(&q, One, &z)
	shift := uint(shiftInt.Uint64())
	if negative {
		shift++
		z.Sub(One, &z) // z < One after the mod
	}

	zpow := new(uint256.Int).Set(&z)
	result := new(uint256.Int).Set(One)
	var term uint256.Int
	for i, coef := range expCoefs {
		if i > 0 {
			zpow.Div(zpow.Mul(zpow, &z), One)
		}
		result.Add(result, term.Div(term.Mul(coef, zpow), One))
	}

	if negative {
		return result.Rsh(result, shift), nil
	}
	if !term.Rsh(result, 256-shift).IsZero() {
		return new(uint256.Int).SetAllOne(), nil
	}
	return result.Lsh(result, shift), nil
}

func updateAssetLiability(
	assetAmount *uint256.Int,
	assetIncrease bool,
	liabilityAmount *uint256.Int,
	liabilityIncrease, checkLimit bool,
	lp *LP,
) error {
	liability, overflow := new(uint256.Int).AddOverflow(lp.Liability, liabilityAmount)

	if !checkLimit && (overflow || liability.Gt(lp.LiabilityLimit)) {
		return ErrLpLimitReach
	}

	if !assetAmount.IsZero() {
		if assetIncrease {
			lp.Asset = new(uint256.Int).Add(lp.Asset, assetAmount)
		} else {
			if lp.Asset.Lt(assetAmount) {
				return ErrBeNegative
			}
			lp.Asset = new(uint256.Int).Sub(lp.Asset, assetAmount)
		}
	}
	if !liabilityAmount.IsZero() {
		if liabilityIncrease {
			lp.Liability = liability
		} else {
			diff, underflow := new(uint256.Int).SubOverflow(lp.Liability, liabilityAmount)
			if underflow {
				return ErrBeNegative
			}
			lp.Liability = diff
		}
	}

	return nil
}
