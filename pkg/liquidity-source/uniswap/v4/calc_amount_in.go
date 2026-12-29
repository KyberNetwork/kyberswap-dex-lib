package uniswapv4

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// Helpers for hooks to answer CalcIn (CalcOut=false), which reverses exact-in.

// GrossBeforeFee inverts an exact-in fee deduction net = gross - floor(gross*feeNum/feeDenom): it returns the min
// gross leaving at least net, i.e. floor((net-1)*feeDenom/(feeDenom-feeNum)) + 1. feeNum must be < feeDenom.
// A gross past 256 bits, or a fee that takes everything, saturates to the max uint256.
func GrossBeforeFee(net, feeNum, feeDenom *uint256.Int) *uint256.Int {
	var gross, denom uint256.Int
	if net.IsZero() {
		return &gross
	}
	if !feeNum.Lt(feeDenom) {
		return gross.Set(big256.UMax)
	}
	gross.SubUint64(net, 1)
	if _, overflow := gross.MulDivOverflow(&gross, feeDenom, denom.Sub(feeDenom, feeNum)); overflow ||
		gross.Eq(big256.UMax) {
		return gross.Set(big256.UMax)
	}
	return gross.AddUint64(&gross, 1)
}

// maxAmountBits bounds MinAmountIn's search to uint256 amounts.
const maxAmountBits = 256

// MinAmountIn returns the min amountIn with calcAmountOut(amountIn) >= amountOut, for hooks that only price
// exact-in. calcAmountOut must be non-decreasing where it succeeds, and may error outside the tradable range: below
// a successful amountIn an error means too little input, above it the end of the range. It brackets from guess
// (amountOut if nil) by halving/doubling, then bisects. calcAmountOut must not retain amountIn, which gets reused.
func MinAmountIn(amountOut, guess *uint256.Int,
	calcAmountOut func(amountIn *uint256.Int) (*uint256.Int, error)) (*uint256.Int, error) {
	if amountOut == nil || amountOut.IsZero() {
		return nil, ErrInvalidAmountOut
	}
	probe := func(amountIn *uint256.Int) (reached, valid bool) {
		out, err := calcAmountOut(amountIn)
		return err == nil && !out.Lt(amountOut), err == nil
	}

	// find a valid amountIn: halve from guess, then double from it
	start := amountOut
	if guess != nil && !guess.IsZero() {
		start = guess
	}
	hi := new(uint256.Int).Set(start)
	reached, valid := probe(hi)
	for !valid && hi.GtUint64(1) {
		reached, valid = probe(hi.Rsh(hi, 1))
	}
	if !valid {
		hi.Set(start)
	}
	for !valid {
		if hi.BitLen() >= maxAmountBits {
			return nil, ErrAmountOutUnreachable
		}
		reached, valid = probe(hi.Lsh(hi, 1))
	}

	var lo, mid uint256.Int // lo does not reach amountOut, hi does
	if reached {
		for hi.GtUint64(1) { // halve down to a bracket
			if r, _ := probe(mid.Rsh(hi, 1)); !r {
				lo.Set(&mid)
				break
			}
			hi.Set(&mid)
		}
	} else {
		for lo.Set(hi); ; lo.Set(hi) { // double up to a bracket
			if hi.BitLen() >= maxAmountBits {
				return nil, ErrAmountOutUnreachable
			} else if reached, valid = probe(hi.Lsh(hi, 1)); reached || !valid {
				break
			}
		}
		for !reached { // hi is past the tradable range: look below it for an amountIn that reaches
			if !mid.Sub(hi, &lo).GtUint64(1) {
				return nil, ErrAmountOutUnreachable
			} else if reached, valid = probe(mid.Add(&lo, mid.Rsh(&mid, 1))); reached || !valid {
				hi.Set(&mid)
			} else {
				lo.Set(&mid)
			}
		}
	}

	for mid.Sub(hi, &lo).GtUint64(1) { // lo < hi: the midpoint is lo+(hi-lo)/2, which cannot overflow
		if r, _ := probe(mid.Add(&lo, mid.Rsh(&mid, 1))); r {
			hi.Set(&mid)
		} else {
			lo.Set(&mid)
		}
	}
	return hi, nil
}
