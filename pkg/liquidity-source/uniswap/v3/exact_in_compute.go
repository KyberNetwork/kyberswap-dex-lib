package uniswapv3

import (
	"github.com/holiman/uint256"
)

// stepTarget is the input a step of the quoter needs to reach its target, for the step's start, target and liquidity.
type stepTarget struct {
	price, target, liquidity, amountIn uint256.Int
	ok                                 bool
}

// computeStep is ComputeSwapStep for the quoter's steps, with amountInPlusFee for amountIn and feeAmount, whose sum is
// all the loop reads of them. For an exact input (remaining below 2^255):
//   - the input that reaches the target is kept for the step's start, target and liquidity, which every input
//     resumed from the quoter's front shares;
//   - a step that stops short of its target takes all that is left (ComputeSwapStep's fee is what is left less
//     amountIn), so amountIn is not computed again at the price reached. Computing it there could not fail: it is
//     amountIn at the target, which did not fail, over a part of the same price range.
//
// Otherwise it is ComputeSwapStep's own.
func (l *exactInLoop) computeStep(sqrtPCurrentX96, sqrtPTargetX96, liquidity, amountRemaining *uint256.Int,
	feePips FeeAmount, sqrtPNextX96, amountInPlusFee, amountOut *uint256.Int) error {
	if amountRemaining.Sign() < 0 {
		var amountIn, feeAmount uint256.Int
		if err := ComputeSwapStep(sqrtPCurrentX96, sqrtPTargetX96, liquidity, amountRemaining, feePips, sqrtPNextX96,
			&amountIn, amountOut, &feeAmount); err != nil {
			return err
		}
		amountInPlusFee.Add(&amountIn, &feeAmount)
		return nil
	}
	zeroForOne := !sqrtPCurrentX96.Lt(sqrtPTargetX96)
	t := &l.target
	if !t.ok || !t.price.Eq(sqrtPCurrentX96) || !t.target.Eq(sqrtPTargetX96) || !t.liquidity.Eq(liquidity) {
		t.ok = false
		if zeroForOne {
			if err := GetAmount0DeltaV2(sqrtPTargetX96, sqrtPCurrentX96, liquidity, true, &t.amountIn); err != nil {
				return err
			}
		} else if err := GetAmount1DeltaV2(sqrtPCurrentX96, sqrtPTargetX96, liquidity, true, &t.amountIn); err != nil {
			return err
		}
		t.price, t.target, t.liquidity, t.ok = *sqrtPCurrentX96, *sqrtPTargetX96, *liquidity, true
	}
	var amountRemainingLessFee uint256.Int
	if _, err := mulDivSmall(&amountRemainingLessFee, amountRemaining, maxFeeInt-uint64(feePips),
		maxFeeInt); err != nil {
		return err
	}
	if !amountRemainingLessFee.Lt(&t.amountIn) {
		sqrtPNextX96.Set(sqrtPTargetX96)
	} else if err := GetNextSqrtPriceFromInput(sqrtPCurrentX96, liquidity, &amountRemainingLessFee, zeroForOne,
		sqrtPNextX96); err != nil {
		return err
	}

	if zeroForOne {
		if err := GetAmount1DeltaV2(sqrtPNextX96, sqrtPCurrentX96, liquidity, false, amountOut); err != nil {
			return err
		}
	} else if err := GetAmount0DeltaV2(sqrtPCurrentX96, sqrtPNextX96, liquidity, false, amountOut); err != nil {
		return err
	}

	if !sqrtPNextX96.Eq(sqrtPTargetX96) {
		amountInPlusFee.Set(amountRemaining) // amountIn plus (amountRemaining - amountIn)
		return nil
	}
	inexact, err := mulDivSmall(amountInPlusFee, &t.amountIn, uint64(feePips), maxFeeInt-uint64(feePips))
	if err != nil {
		return err
	} else if inexact {
		if amountInPlusFee.Eq(maxUint256) {
			return errInvariant
		}
		amountInPlusFee.AddUint64(amountInPlusFee, 1)
	}
	amountInPlusFee.Add(amountInPlusFee, &t.amountIn)
	return nil
}
