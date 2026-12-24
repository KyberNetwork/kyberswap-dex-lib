package lotflow

import (
	"github.com/KyberNetwork/int256"
	v3Utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"

	uniswapv3 "github.com/KyberNetwork/kyberswap-dex-lib/pkg/liquidity-source/uniswap/v3"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Exact integer helpers. Every Solidity mulDiv/floor/ceil is reproduced bit for bit (mulDiv keeps the
// 512-bit product); tick math goes through dex-lib's uniswap v3 TickMath. A result that leaves uint256
// or a zero divisor panics, which the hook's entry points recover as ErrNumeric.

var (
	bigBps  = uint256.NewInt(10_000)
	bigE18  = big256.BONE
	bigE36  = new(uint256.Int).Mul(big256.BONE, big256.BONE)
	bigQ64  = new(uint256.Int).Lsh(big256.U1, 64)
	bigQ96  = new(uint256.Int).Lsh(big256.U1, 96)
	bigQ128 = new(uint256.Int).Lsh(big256.U1, 128)
	bigQ192 = new(uint256.Int).Lsh(big256.U1, 192)
	maxU128 = new(uint256.Int).SubUint64(bigQ128, 1)

	MinSqrtPrice = uniswapv3.MinSqrtRatioU256
	MaxSqrtPrice = uniswapv3.MaxSqrtRatioU256P1 // TickMath.MAX_SQRT_PRICE (exclusive bound)
)

func check(bad bool) {
	if bad {
		panic("lotflow: uint256 overflow or division by zero")
	}
}

func add(a, b *uint256.Int) *uint256.Int {
	z, overflow := new(uint256.Int).AddOverflow(a, b)
	check(overflow)
	return z
}

// sub = a - b where the result must not be negative.
func sub(a, b *uint256.Int) *uint256.Int {
	z, underflow := new(uint256.Int).SubOverflow(a, b)
	check(underflow)
	return z
}

func mul(a, b *uint256.Int) *uint256.Int {
	z, overflow := new(uint256.Int).MulOverflow(a, b)
	check(overflow)
	return z
}

func absDiff(a, b *uint256.Int) *uint256.Int {
	z := new(uint256.Int)
	if a.Lt(b) {
		a, b = b, a
	}
	return z.Sub(a, b)
}

// pow10 = 10^n; 1 for n <= 0.
func pow10(n int) *uint256.Int {
	check(n > 77)
	return new(uint256.Int).Exp(big256.U10, uint256.NewInt(uint64(max(n, 0))))
}

// mulDiv = floor(a*b/d).
func mulDiv(a, b, d *uint256.Int) *uint256.Int {
	z, overflow := new(uint256.Int).MulDivOverflow(a, b, d)
	check(overflow || d.IsZero())
	return z
}

// mulDivUp = ceil(a*b/d).
func mulDivUp(a, b, d *uint256.Int) *uint256.Int {
	z := new(uint256.Int)
	check(d.IsZero() || v3Utils.MulDivRoundingUpV2(a, b, d, z) != nil)
	return z
}

// divUp = ceil(a/d).
func divUp(a, d *uint256.Int) *uint256.Int {
	check(d.IsZero())
	q, r := new(uint256.Int).DivMod(a, d, new(uint256.Int))
	if !r.IsZero() {
		q.AddUint64(q, 1)
	}
	return q
}

// bpsUp = floor(x*(1e4+bps)/1e4); bpsDown = floor(x*(1e4-bps)/1e4).
func bpsUp(x *uint256.Int, bps uint64) *uint256.Int {
	return mulDiv(x, add(bigBps, uint256.NewInt(bps)), bigBps)
}

func bpsDown(x *uint256.Int, bps uint64) *uint256.Int {
	return mulDiv(x, sub(bigBps, uint256.NewInt(bps)), bigBps)
}

// sqrtRatio = floor(sqrt(floor(a*2^192/d))). The ratio itself can reach 2^312 (a = 1e36, d = 1).
func sqrtRatio(a, d *uint256.Int) *uint256.Int {
	check(d.IsZero())
	q, overflow := new(uint256.Int).MulDivOverflow(a, bigQ192, d)
	if !overflow {
		return q.Sqrt(q)
	}
	// Newton from above the root; floor(floor(N/x)/d) = floor(N/(x*d))
	x := new(uint256.Int).Lsh(big256.U1, uint(a.BitLen()+192-d.BitLen())/2+1)
	for {
		y := mulDiv(a, bigQ192, x)
		y.Div(y, d).Add(y, x).Rsh(y, 1)
		if !y.Lt(x) {
			return x
		}
		x = y
	}
}

// SqrtPriceAtTick is TickMath.getSqrtPriceAtTick.
func SqrtPriceAtTick(tick int) (*uint256.Int, error) {
	var r uint256.Int
	if err := uniswapv3.GetSqrtRatioAtTick(tick, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// TickAtSqrtPrice is TickMath.getTickAtSqrtPrice.
func TickAtSqrtPrice(sqrtP *uint256.Int) (int, error) {
	return uniswapv3.GetTickAtSqrtRatio(sqrtP)
}

// amount0Delta / amount1Delta are SqrtPriceMath.getAmount0Delta / getAmount1Delta (unsigned form).
// liq is a uint128, so liq<<96 fits.
func amount0Delta(sa, sb, liq *uint256.Int, roundUp bool) *uint256.Int {
	if sa.Gt(sb) {
		sa, sb = sb, sa
	}
	n1 := new(uint256.Int).Lsh(liq, 96)
	n2 := new(uint256.Int).Sub(sb, sa)
	if roundUp {
		return divUp(mulDivUp(n1, n2, sb), sa)
	}
	q := mulDiv(n1, n2, sb)
	check(sa.IsZero())
	return q.Div(q, sa)
}

func amount1Delta(sa, sb, liq *uint256.Int, roundUp bool) *uint256.Int {
	if sa.Gt(sb) {
		sa, sb = sb, sa
	}
	if roundUp {
		return mulDivUp(liq, new(uint256.Int).Sub(sb, sa), bigQ96)
	}
	return mulDiv(liq, new(uint256.Int).Sub(sb, sa), bigQ96)
}

// positionAmounts is v4 Pool.modifyLiquidity's amount calculation for a position [lower, upper]
// with |liquidityDelta| = liq at (sqrtP, tick): rounded up when adding, down when removing.
func positionAmounts(sqrtP *uint256.Int, tick, lower, upper int, liq *uint256.Int, add bool) (amt0, amt1 *uint256.Int,
	err error) {
	sl, err := SqrtPriceAtTick(lower)
	if err != nil {
		return nil, nil, err
	}
	su, err := SqrtPriceAtTick(upper)
	if err != nil {
		return nil, nil, err
	}
	switch {
	case tick < lower:
		return amount0Delta(sl, su, liq, add), new(uint256.Int), nil
	case tick < upper:
		return amount0Delta(sqrtP, su, liq, add), amount1Delta(sl, sqrtP, liq, add), nil
	default:
		return new(uint256.Int), amount1Delta(sl, su, liq, add), nil
	}
}

// signedOf reads a uint256 holding a two's-complement int256.
func signedOf(x *uint256.Int) *int256.Int { return (*int256.Int)(x) }

// unsignedOf is the two's-complement word of an int256.
func unsignedOf(x *int256.Int) *uint256.Int { return (*uint256.Int)(x) }
