package angletransmuter

import (
	"github.com/holiman/uint256"
	"github.com/samber/lo"

	u256 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var (
	BASE_9  = u256.TenPow(9)
	BASE_12 = u256.TenPow(12)
	BASE_18 = u256.TenPow(18)
	BASE_27 = u256.TenPow(27)

	MAX_BURN_FEE = uint256.NewInt(999_000_000)

	newBASE18 = func() *uint256.Int {
		return new(uint256.Int).Set(BASE_18)
	}
)

// getNormalizer returns ts.normalizer. Snapshots without it predate normalizer tracking;
// every such snapshot was taken while the deployed contracts held BASE_27.
func (ts *TransmuterState) getNormalizer() *uint256.Int {
	if ts.Normalizer == nil || ts.Normalizer.Sign() == 0 {
		return BASE_27
	}
	return ts.Normalizer
}

func (ts *TransmuterState) getTotalNormalizedStables() *uint256.Int {
	if ts.NormalizedStables == nil {
		return ts.TotalStablecoinIssued
	}
	return ts.NormalizedStables
}

// _checkMintCap mirrors the deployed Swapper's hard-cap check. Parallel's _checkHardCaps takes
// the normalized delta: normalizedDelta = amountOut.mulDiv(BASE_27, normalizer, Ceil), revert when
// (collat.normalizedStables + normalizedDelta) * normalizer / BASE_27 > stablecoinCap. Angle's
// takes the denormalized output: revert when
// amountOut + collat.normalizedStables * normalizer / BASE_27 > stablecoinCap.
func _checkMintCap(collatInfo *CollateralState, amountOut *uint256.Int, ts *TransmuterState, stablecoinCap *uint256.Int) error {
	if stablecoinCap == nil {
		return nil
	}
	if ts.Normalizer == nil {
		if new(uint256.Int).Add(amountOut, collatInfo.StablecoinsFromCollateral).Gt(stablecoinCap) {
			return ErrInvalidSwap
		}
		return nil
	}
	normalizer := ts.Normalizer
	if ts.IsAngle {
		product, overflow := new(uint256.Int).MulOverflow(collatInfo.NormalizedStables, normalizer)
		if overflow {
			return ErrMulOverflow
		}
		issued := new(uint256.Int).Div(product, BASE_27)
		total, overflow := new(uint256.Int).AddOverflow(amountOut, issued)
		if overflow {
			return ErrMulOverflow
		}
		if total.Gt(stablecoinCap) {
			return ErrInvalidSwap
		}
		return nil
	}
	delta := u256.MulDivUp(new(uint256.Int), amountOut, BASE_27, normalizer)
	total, overflow := new(uint256.Int).AddOverflow(collatInfo.NormalizedStables, delta)
	if overflow {
		return ErrMulOverflow
	}
	product, overflow := new(uint256.Int).MulOverflow(total, normalizer)
	if overflow {
		return ErrMulOverflow
	}
	if new(uint256.Int).Div(product, BASE_27).Gt(stablecoinCap) {
		return ErrInvalidSwap
	}
	return nil
}

func _quoteMintExactInput(
	oracleValue *uint256.Int,
	amountIn *uint256.Int,
	collatInfo *CollateralState,
	ts *TransmuterState,
	stablecoinCap *uint256.Int,
	collatDecimal uint8,
) (*uint256.Int, error) {
	amountOut := new(uint256.Int).Mul(oracleValue, amountIn)
	convertDecimalTo(amountOut, 18+collatDecimal, 18)
	amountOut, err := _quoteFees(collatInfo, MintExactInput, amountOut, ts)
	if err != nil {
		return nil, err
	}
	if err := _checkMintCap(collatInfo, amountOut, ts, stablecoinCap); err != nil {
		return nil, err
	}
	return amountOut, nil
}

// nolint
func _quoteMintExactOutput(
	oracleValue *uint256.Int,
	amountOut *uint256.Int,
	collatInfo *CollateralState,
	ts *TransmuterState,
	stablecoinCap *uint256.Int,
) (*uint256.Int, error) {
	if err := _checkMintCap(collatInfo, amountOut, ts, stablecoinCap); err != nil {
		return nil, err
	}
	amountIn, err := _quoteFees(collatInfo, MintExactOutput, amountOut, ts)
	if err != nil {
		return nil, err
	}
	amountIn.Div(amountIn, oracleValue)
	return amountIn, nil
}

// nolint
func _quoteBurnExactOutput(
	oracleValue *uint256.Int,
	ratio *uint256.Int,
	amountOut *uint256.Int,
	collatInfo *CollateralState,
	ts *TransmuterState,
) (*uint256.Int, error) {
	amountIn, overflow := new(uint256.Int).MulDivOverflow(amountOut, oracleValue, ratio)
	if overflow {
		return nil, ErrMulOverflow
	}
	amountIn, err := _quoteFees(collatInfo, BurnExactOutput, amountIn, ts)
	if err != nil {
		return nil, err
	}
	return amountIn, nil
}

func _quoteBurnExactInput(
	oracleValue *uint256.Int,
	ratio *uint256.Int,
	amountIn *uint256.Int,
	collatInfo *CollateralState,
	ts *TransmuterState,
	collatDecimal uint8,
) (*uint256.Int, error) {
	amountOut, err := _quoteFees(collatInfo, BurnExactInput, amountIn, ts)
	if err != nil {
		return nil, err
	}
	_, overflow := amountOut.MulDivOverflow(amountOut, ratio, oracleValue)
	if overflow {
		return nil, ErrMulOverflow
	}
	convertDecimalTo(amountOut, 18, collatDecimal)
	return amountOut, nil
}

func _quoteFees(
	collatInfo *CollateralState,
	quoteType QuoteType,
	amountStable *uint256.Int,
	ts *TransmuterState,
) (*uint256.Int, error) {
	// The breakpoint loop consumes amountStable in place; never alias the caller's amountIn,
	// which checkAmounts reads after the quote.
	amountStable = new(uint256.Int).Set(amountStable)
	var err error
	isMint := _isMint(quoteType)
	isExact := _isExact(quoteType)

	fees := collatInfo.Fees

	n := lo.Ternary(isMint, len(collatInfo.Fees.XFeeMint), len(collatInfo.Fees.XFeeBurn))

	var currentExposure, stablecoinsIssued, otherStablecoinSupply *uint256.Int
	if ts.Normalizer == nil {
		// Snapshot without a tracked normalizer: price the fee curve from the stored denormalized
		// issuance, numerator and denominator in the same (denormalized) units. Per-collateral
		// issuance is StablecoinsFromCollateral: snapshots written before this change hold the
		// TOTAL issuance in StablecoinsIssued (second return of getIssuedByCollateral).
		if ts.TotalStablecoinIssued.Sign() == 0 || n == 1 {
			return _computeFee(quoteType, amountStable, lo.TernaryF(isMint,
				func() *uint256.Int { return fees.YFeeMint[0] }, func() *uint256.Int { return fees.YFeeBurn[0] }))
		}
		currentExposure, _ = new(uint256.Int).MulDivOverflow(collatInfo.StablecoinsFromCollateral, BASE_18, ts.TotalStablecoinIssued)
		stablecoinsIssued = new(uint256.Int).Set(collatInfo.StablecoinsFromCollateral)
		otherStablecoinSupply = new(uint256.Int).Sub(ts.TotalStablecoinIssued, stablecoinsIssued)
	} else {
		// Deployed Swapper.sol _quoteFees: early return on ts.normalizedStables == 0 || n == 1;
		// currentExposure = collat.normalizedStables * BASE_18 / ts.normalizedStables;
		// stablecoinsIssued = collat.normalizedStables * normalizer / BASE_27;
		// otherStablecoinSupply = normalizer * ts.normalizedStables / BASE_27 - stablecoinsIssued.
		// Each product is a checked Solidity mul: on overflow the contract reverts.
		if ts.NormalizedStables.Sign() == 0 || n == 1 {
			return _computeFee(quoteType, amountStable, lo.TernaryF(isMint,
				func() *uint256.Int { return fees.YFeeMint[0] }, func() *uint256.Int { return fees.YFeeBurn[0] }))
		}
		normalizer := ts.Normalizer
		var overflow bool
		currentExposure, overflow = new(uint256.Int).MulOverflow(collatInfo.NormalizedStables, BASE_18)
		if overflow {
			return nil, ErrMulOverflow
		}
		currentExposure.Div(currentExposure, ts.NormalizedStables)
		stablecoinsIssued, overflow = new(uint256.Int).MulOverflow(collatInfo.NormalizedStables, normalizer)
		if overflow {
			return nil, ErrMulOverflow
		}
		stablecoinsIssued.Div(stablecoinsIssued, BASE_27)
		totalIssued, overflow := new(uint256.Int).MulOverflow(normalizer, ts.NormalizedStables)
		if overflow {
			return nil, ErrMulOverflow
		}
		otherStablecoinSupply = new(uint256.Int).Sub(new(uint256.Int).Div(totalIssued, BASE_27), stablecoinsIssued)
	}

	amount := uint256.NewInt(0)

	i := findLowerBound(isMint,
		lo.Ternary(isMint, lo.Map(fees.XFeeMint, func(item *uint256.Int, index int) *uint256.Int {
			return new(uint256.Int).Mul(item, BASE_9)
		}), lo.Map(fees.XFeeBurn, func(item *uint256.Int, index int) *uint256.Int {
			return new(uint256.Int).Mul(item, BASE_9)
		})),
		BASE_9,
		currentExposure,
	)

	var lowerExposure, upperExposure, lowerFees, upperFees *uint256.Int
	amountToNextBreakPoint := new(uint256.Int)
	var temp uint256.Int

	for i < n-1 {
		if isMint {
			lowerExposure = fees.XFeeMint[i]
			upperExposure = fees.XFeeMint[i+1]
			lowerFees = fees.YFeeMint[i]
			upperFees = fees.YFeeMint[i+1]

			amountToNextBreakPoint.Sub(
				new(uint256.Int).Div(
					new(uint256.Int).Mul(otherStablecoinSupply, upperExposure),
					new(uint256.Int).Sub(BASE_9, upperExposure),
				),
				stablecoinsIssued,
			)
		} else {
			lowerExposure = fees.XFeeBurn[i]
			upperExposure = fees.XFeeBurn[i+1]
			lowerFees = fees.YFeeBurn[i]
			upperFees = fees.YFeeBurn[i+1]

			amountToNextBreakPoint.Sub(
				stablecoinsIssued,
				new(uint256.Int).Div(
					new(uint256.Int).Mul(otherStablecoinSupply, upperExposure),
					new(uint256.Int).Sub(BASE_9, upperExposure),
				),
			)
		}

		currentFees, amountFromPrevBreakPoint := new(uint256.Int), new(uint256.Int)
		if new(uint256.Int).Mul(lowerExposure, BASE_9).Eq(currentExposure) {
			currentFees = lowerFees
		} else if lowerFees.Eq(upperFees) {
			currentFees = lowerFees
		} else {
			if isMint {
				amountFromPrevBreakPoint.Sub(
					stablecoinsIssued,
					new(uint256.Int).Div(
						new(uint256.Int).Mul(otherStablecoinSupply, lowerExposure),
						new(uint256.Int).Sub(BASE_9, lowerExposure),
					),
				)
			} else {
				amountFromPrevBreakPoint.Sub(
					new(uint256.Int).Div(
						new(uint256.Int).Mul(otherStablecoinSupply, lowerExposure),
						new(uint256.Int).Sub(BASE_9, lowerExposure),
					),
					stablecoinsIssued,
				)
			}

			currentFees.Add(
				lowerFees,
				new(uint256.Int).Div(
					new(uint256.Int).Mul(new(uint256.Int).Sub(upperFees, lowerFees), amountFromPrevBreakPoint),
					new(uint256.Int).Add(amountToNextBreakPoint, amountFromPrevBreakPoint),
				),
			)
		}

		amountToNextBreakPointNormalizer := new(uint256.Int)
		if isExact {
			amountToNextBreakPointNormalizer.Set(amountToNextBreakPoint)
		} else {
			temp.Add(upperFees, currentFees).Div(&temp, u256.U2)
			if isMint {
				amountToNextBreakPointNormalizer, err = _invertFeeMint(amountToNextBreakPoint, &temp)
			} else {
				amountToNextBreakPointNormalizer, err = _applyFeeBurn(amountToNextBreakPoint, &temp)
			}
			if err != nil {
				return nil, err
			}
		}

		if !amountToNextBreakPointNormalizer.Lt(amountStable) {
			midFee := new(uint256.Int)
			if isExact {
				midFee.Add(
					currentFees,
					u256.MulDivUp(&temp,
						amountStable,
						new(uint256.Int).Sub(upperFees, currentFees),
						new(uint256.Int).Mul(amountToNextBreakPointNormalizer, u256.U2)),
				)
			} else {
				// Swapper.sol: ac4 = BASE_9.mulDiv(2 * amountStable * (upperFees - currentFees),
				// amountToNextBreakPoint, Ceil)
				ac4 := new(uint256.Int).Sub(upperFees, currentFees)
				ac4.Mul(ac4, u256.U2).Mul(ac4, amountStable)
				u256.MulDivUp(ac4, BASE_9, ac4, amountToNextBreakPoint)

				if isMint {
					// Swapper.sol: midFee = (Math.sqrt((BASE_9 + currentFees)**2 + ac4, Ceil) + currentFees
					// - BASE_9) / 2; the sqrt rounds up, the final /2 rounds down.
					radicand := new(uint256.Int).Add(
						new(uint256.Int).Exp(new(uint256.Int).Add(BASE_9, currentFees), u256.U2), ac4)
					root := new(uint256.Int).Sqrt(radicand)
					if new(uint256.Int).Mul(root, root).Lt(radicand) {
						root.Add(root, u256.U1)
					}
					midFee.Div(midFee.Sub(midFee.Add(root, currentFees), BASE_9), u256.U2)
				} else {
					baseMinusCurrentSquared := new(uint256.Int)
					baseMinusCurrentSquared.Exp(baseMinusCurrentSquared.Sub(BASE_9, currentFees), u256.U2)
					// Mathematically, this condition is always verified, but rounding errors may make this
					// mathematical invariant break, in which case we consider that the square root is null
					if baseMinusCurrentSquared.Lt(ac4) {
						midFee.Div(
							midFee.Add(currentFees, BASE_9),
							u256.U2,
						)
					} else {
						// Swapper.sol: Math.mulDiv(currentFees + BASE_9 - sqrt(..., Floor), 1, 2, Ceil)
						midFee.Add(
							midFee.Sub(
								midFee.Add(currentFees, BASE_9),
								temp.Sqrt(temp.Sub(baseMinusCurrentSquared, ac4)),
							),
							u256.U1,
						)
						midFee.Div(midFee, u256.U2)
					}
				}
			}
			res, err := _computeFee(quoteType, amountStable, midFee)
			if err != nil {
				return nil, err
			}
			return amount.Add(amount, res), nil
		} else {
			var fee *uint256.Int
			amountStable.Sub(amountStable, amountToNextBreakPointNormalizer)
			if !isExact {
				// Swapper.sol: amount += !isExact ? amountToNextBreakPoint : ...
				fee = new(uint256.Int).Set(amountToNextBreakPoint)
			} else {
				temp.Add(upperFees, currentFees).Div(&temp, u256.U2)
				if isMint {
					fee, err = _invertFeeMint(amountToNextBreakPoint, &temp)
				} else {
					fee, err = _applyFeeBurn(amountToNextBreakPoint, &temp)
				}
				if err != nil {
					return nil, err
				}
			}

			amount.Add(amount, fee)

			currentExposure.Mul(upperExposure, BASE_9)

			i++

			if isMint {
				stablecoinsIssued.Add(stablecoinsIssued, amountToNextBreakPoint)
			} else {
				stablecoinsIssued.Sub(stablecoinsIssued, amountToNextBreakPoint)
			}
		}
	}

	fee, err := _computeFee(quoteType, amountStable, lo.TernaryF(isMint,
		func() *uint256.Int { return fees.YFeeMint[n-1] }, func() *uint256.Int { return fees.YFeeBurn[n-1] },
	))
	if err != nil {
		return nil, err
	}

	return amount.Add(amount, fee), nil
}

func _isMint(quoteType QuoteType) bool {
	return quoteType == MintExactInput || quoteType == MintExactOutput
}

func _isExact(quoteType QuoteType) bool {
	return quoteType == MintExactOutput || quoteType == BurnExactInput
}

func findLowerBound(
	increasingArray bool,
	array []*uint256.Int,
	_ *uint256.Int,
	element *uint256.Int,
) int {
	if len(array) == 0 {
		return 0
	}
	low := 1
	high := len(array)

	if (increasingArray && !array[high-1].Gt(element)) ||
		(!increasingArray && !array[high-1].Lt(element)) {
		return high - 1
	}

	for low < high {
		mid := (low + high) / 2

		if increasingArray && array[mid].Gt(element) ||
			(!increasingArray && array[mid].Lt(element)) {
			high = mid
		} else {
			low = mid + 1
		}
	}

	return low - 1
}

func _applyFeeMint(amountIn, fees *uint256.Int) (*uint256.Int, error) {
	res := new(uint256.Int)
	if fees.Sign() >= 0 {
		// Consider that if fees are above `BASE_12` this is equivalent to infinite fees
		if !fees.Lt(BASE_12) {
			return nil, ErrInvalidSwap
		}
		// (amountIn * BASE_9) / (BASE_9 + castedFees);
		res.Div(
			res.Mul(amountIn, BASE_9),
			new(uint256.Int).Add(BASE_9, fees),
		)
		return res, nil
	}
	// (amountIn * BASE_9) / (BASE_9 - Math.abs(-fees));
	res.Div(
		res.Mul(amountIn, BASE_9),
		new(uint256.Int).Sub(BASE_9, new(uint256.Int).Abs(fees)),
	)
	return res, nil
}

func _invertFeeMint(amountOut, fees *uint256.Int) (*uint256.Int, error) {
	res := new(uint256.Int)
	if fees.Sign() >= 0 {
		// Consider that if fees are above `BASE_12` this is equivalent to infinite fees
		if !fees.Lt(BASE_12) {
			return nil, ErrInvalidSwap
		}
		// amountOut.mulDiv(BASE_9 + castedFees, BASE_9, Ceil);
		return u256.MulDivUp(res, amountOut, new(uint256.Int).Add(BASE_9, fees), BASE_9), nil
	}
	// amountOut.mulDiv(BASE_9 - Math.abs(-fees), BASE_9, Ceil);
	return u256.MulDivUp(res, amountOut,
		new(uint256.Int).Sub(BASE_9, new(uint256.Int).Abs(fees)), BASE_9), nil
}

func _applyFeeBurn(amountIn, fees *uint256.Int) (*uint256.Int, error) {
	res := new(uint256.Int)
	if fees.Sign() >= 0 {
		if !fees.Lt(MAX_BURN_FEE) {
			return nil, ErrInvalidSwap
		}
		// ((BASE_9 - castedFees) * amountIn) / BASE_9;
		res.Div(
			res.Mul(new(uint256.Int).Sub(BASE_9, fees), amountIn),
			BASE_9,
		)
		return res, nil
	}

	// ((BASE_9 + Math.abs(-fees)) * amountIn) / BASE_9;
	res.Div(
		res.Mul(new(uint256.Int).Add(BASE_9, new(uint256.Int).Abs(fees)), amountIn),
		BASE_9,
	)
	return res, nil
}

func _invertFeeBurn(amountOut, fees *uint256.Int) (*uint256.Int, error) {
	res := new(uint256.Int)
	if fees.Sign() >= 0 {
		if !fees.Lt(MAX_BURN_FEE) {
			return nil, ErrInvalidSwap
		}
		// amountOut.mulDiv(BASE_9, BASE_9 - castedFees, Ceil);
		return u256.MulDivUp(res, amountOut, BASE_9, new(uint256.Int).Sub(BASE_9, fees)), nil
	}
	// amountOut.mulDiv(BASE_9, BASE_9 + Math.abs(-fees), Ceil);
	return u256.MulDivUp(res, amountOut, BASE_9,
		new(uint256.Int).Add(BASE_9, new(uint256.Int).Abs(fees))), nil
}

func _computeFee(
	quoteType QuoteType,
	amount *uint256.Int,
	fees *uint256.Int,
) (*uint256.Int, error) {
	if quoteType == MintExactInput {
		return _applyFeeMint(amount, fees)
	}
	if quoteType == MintExactOutput {
		return _invertFeeMint(amount, fees)
	}
	if quoteType == BurnExactInput {
		return _applyFeeBurn(amount, fees)
	}
	return _invertFeeBurn(amount, fees)
}

func convertDecimalTo(amount *uint256.Int, fromDecimals, toDecimals uint8) *uint256.Int {
	if fromDecimals > toDecimals {
		return amount.Div(amount, u256.TenPow(fromDecimals-toDecimals))
	} else if fromDecimals < toDecimals {
		return amount.Mul(amount, u256.TenPow(toDecimals-fromDecimals))
	}
	return amount
}
