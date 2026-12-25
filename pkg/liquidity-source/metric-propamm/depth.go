package metricpropamm

import (
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

// maxBinBits bounds a bin's input and output in fillInside, so that (I+E)*O fits 256 bits.
const maxBinBits = 127

// walkDepth is Metric's exact-input walk (docs: "Estimate a fill from depth"): cross bins whole,
// then price the bin the order ends in with fillInside.
func (s *PoolSimulator) walkDepth(asks bool, bins []Bin, amountIn *uint256.Int) (*uint256.Int, error) {
	var received, prevIn, prevOut, binIn, binOut uint256.Int
	remaining := *amountIn
	for _, bin := range bins {
		if !bin.CumulativeInput.Gt(&prevIn) {
			continue
		}
		binIn.Sub(bin.CumulativeInput, &prevIn)
		if _, underflow := binOut.SubOverflow(bin.CumulativeVolume, &prevOut); underflow {
			return nil, ErrUnavailableQuote
		}
		prevIn = *bin.CumulativeInput
		prevOut = *bin.CumulativeVolume
		if binOut.IsZero() {
			continue
		}
		if remaining.Lt(&binIn) {
			return received.Add(&received, s.fillInside(asks, bin.Price, &binIn, &binOut, &remaining)), nil
		}
		received.Add(&received, &binOut)
		if remaining.Sub(&remaining, &binIn).IsZero() {
			return &received, nil
		}
	}
	return nil, ErrInsufficientLiquidity
}

// fillInside returns the output for input r (< I) inside a bin of input I, output O and closing price p.
// It never exceeds what the pool pays: the doc's safety margin is subtracted.
func (s *PoolSimulator) fillInside(asks bool, p, I, O, r *uint256.Int) *uint256.Int {
	prop := big256.MulDiv(O, r, I)
	if I.BitLen() > maxBinBits || O.BitLen() > maxBinBits {
		return prop
	}

	// closeIn: whole bin priced at the closing price. 10^d1/10^d0 = 10^-decimalsDiff, one floor.
	var closeIn, E uint256.Int
	var overflow bool
	if asks {
		overflow = mulDivScaled(&closeIn, O, p, big256.U2Pow64, -s.decimalsDiff)
	} else {
		overflow = mulDivScaled(&closeIn, O, big256.U2Pow64, p, s.decimalsDiff)
	}
	if overflow || !closeIn.Gt(I) {
		return prop
	}
	E.Sub(&closeIn, I)
	if E.Gt(I) || (!asks && E.Eq(I)) {
		return prop
	}

	var iMinusE, iPlusE, out uint256.Int
	iMinusE.Sub(I, &E)
	iPlusE.Add(I, &E)
	low := *p
	if asks {
		if low.MulDivOverflow(p, &iMinusE, &iPlusE); low.IsZero() {
			return prop
		}
		// solve (I-E)x + E x^2 = r with 64 fractional bits, root rounded up
		var S, e65, r65 uint256.Int
		S.Lsh(&iMinusE, 64)
		root := ceilSqrtSum(&S, e65.Lsh(&E, 65), r65.Lsh(r, 65))
		out.MulDivOverflow(out.Lsh(O, 65), r, root.Add(root, &S))
	} else {
		if out.MulDivOverflow(O, r, &iMinusE); out.Gt(O) {
			out.Set(O)
		}
		if in := bidIn(&out, &iMinusE, &iPlusE, O, &E); in.Gt(r) {
			out.MulDivOverflow(&out, r, in)
		}
	}

	if _, underflow := out.SubOverflow(&out, margin(&out, &low)); underflow || out.Lt(prop) {
		return prop
	}
	if out.Gt(O) {
		out.Set(O)
	}
	return &out
}

// mulDivScaled sets res = floor(x*10^exp * num / den) with a 512-bit product, and reports an overflow.
func mulDivScaled(res, x, num, den *uint256.Int, exp int) (overflow bool) {
	var scaled uint256.Int
	if exp > 0 {
		if _, overflow = scaled.MulOverflow(x, big256.TenPow(exp)); overflow {
			return true
		}
		x = &scaled
	} else if exp < 0 {
		if _, overflow = scaled.MulOverflow(den, big256.TenPow(-exp)); overflow {
			return true
		}
		den = &scaled
	}
	_, overflow = res.MulDivOverflow(x, num, den)
	return overflow
}

// bidIn is the bids input charged for output o: ceil(o(I-E)N / (O(N-Eo))), N = (I+E)O-Eo.
// o(I-E)N/(N-Eo) is at most O*I, so dividing by N-Eo first keeps it in MulDiv; nested ceils equal the one ceil.
func bidIn(o, iMinusE, iPlusE, O, E *uint256.Int) *uint256.Int {
	var num, den, t uint256.Int
	t.Mul(E, o)
	num.Sub(num.Mul(iPlusE, O), &t)
	den.Sub(&num, &t)
	return big256.DivUp(big256.MulDivUp(&t, t.Mul(o, iMinusE), &num, &den), O)
}

// margin(a) = ceil(2a/low) + 1.
func margin(a, low *uint256.Int) *uint256.Int {
	var m uint256.Int
	res := big256.DivUp(m.Lsh(a, 1), low)
	return res.AddUint64(res, 1)
}

// ceilSqrtSum is ceil(sqrt(a*a + b*c)); the sum must fit 512 bits and the root 255.
func ceilSqrtSum(a, b, c *uint256.Int) *uint256.Int {
	hi, lo := big256.Mul512(a, a)
	hi2, lo2 := big256.Mul512(b, c)
	_, carry := lo.AddOverflow(&lo, &lo2)
	if hi.Add(&hi, &hi2); carry {
		hi.AddUint64(&hi, 1)
	}

	root, top := new(uint256.Int), lo
	if hi.IsZero() {
		root.Sqrt(&top)
	} else {
		// The root of the top 256 bits is good to 127 bits, and one Newton step (root + sum/root) / 2 doubles that.
		// The sum is divided product by product, each with MulDiv.
		n := uint(hi.BitLen()+1) &^ 1
		var t uint256.Int
		top.Or(t.Lsh(&hi, 256-n), top.Rsh(&lo, n))
		root.Lsh(root.Sqrt(&top), n/2)
		var q1, q2 uint256.Int
		q1.MulDivOverflow(a, a, root)
		q2.MulDivOverflow(b, c, root)
		root.Rsh(root.Add(root, q1.Add(&q1, &q2)), 1)
	}

	// The estimate is off by a few units at most.
	for squareLt(root, &hi, &lo) {
		root.AddUint64(root, 1)
	}
	for !root.IsZero() {
		var below uint256.Int
		if squareLt(below.SubUint64(root, 1), &hi, &lo) {
			break
		}
		root.Set(&below)
	}
	return root
}

// squareLt reports whether x*x < hi*2^256+lo.
func squareLt(x, hi, lo *uint256.Int) bool {
	h, l := big256.Mul512(x, x)
	if c := h.Cmp(hi); c != 0 {
		return c < 0
	}
	return l.Lt(lo)
}
