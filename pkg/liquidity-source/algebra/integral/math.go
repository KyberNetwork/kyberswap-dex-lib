package integral

import (
	"github.com/KyberNetwork/int256"
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"
)

// addDelta adds the signed liquidity delta d, negated when neg, to z in place.
func addDelta(z *uint256.Int, d *int256.Int, neg bool) error {
	var abs uint256.Int
	abs.Abs((*uint256.Int)(d))
	if (d.Sign() >= 0) != neg || d.IsZero() {
		if _, overflow := z.AddOverflow(z, &abs); overflow {
			return ErrLiquidityAdd
		}
		return nil
	}
	if _, underflow := z.SubOverflow(z, &abs); underflow {
		return ErrLiquiditySub
	}
	return nil
}

func ToUInt256(x *int256.Int) (*uint256.Int, error) {
	var res = new(uint256.Int)
	if err := v3Utils.ToUInt256(x, res); err != nil {
		return nil, err
	}

	return res, nil
}

// inputTokenDelta is getInputTokenDelta01 when zeroToOne, else getInputTokenDelta10.
func inputTokenDelta(zeroToOne bool, res, to, from, liquidity *uint256.Int) error {
	if zeroToOne {
		return getInputTokenDelta01(res, to, from, liquidity)
	}
	return getInputTokenDelta10(res, to, from, liquidity)
}

// outputTokenDelta is getOutputTokenDelta01 when zeroToOne, else getOutputTokenDelta10.
func outputTokenDelta(zeroToOne bool, res, to, from, liquidity *uint256.Int) error {
	if zeroToOne {
		return getOutputTokenDelta01(res, to, from, liquidity)
	}
	return getOutputTokenDelta10(res, to, from, liquidity)
}

// feeDenominatorBits is the bit length of FEE_DENOMINATOR; a factor below it times an amount of at
// most 256-feeDenominatorBits bits fits in 256 bits.
const feeDenominatorBits = 20

// mulDivFeeDenominator sets z = floor(x*y/FEE_DENOMINATOR), as z.MulDivOverflow(x, y, FEE_DENOMINATOR),
// and reports whether the quotient overflowed. y must be at most FEE_DENOMINATOR. When the product
// fits in 256 bits it divides that product by the single-word denominator instead of taking the
// 512-bit path; the quotient is the same.
func mulDivFeeDenominator(z, x, y *uint256.Int) bool {
	if x.BitLen() <= 256-feeDenominatorBits && y.BitLen() <= feeDenominatorBits {
		z.Mul(x, y)
		z.Div(z, FEE_DENOMINATOR)
		return false
	}
	_, overflow := z.MulDivOverflow(x, y, FEE_DENOMINATOR)
	return overflow
}
