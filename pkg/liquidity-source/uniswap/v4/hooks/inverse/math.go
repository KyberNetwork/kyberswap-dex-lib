package inverse

import (
	"errors"

	v3utils "github.com/KyberNetwork/uniswapv3-sdk-uint256/utils"
	"github.com/holiman/uint256"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/util/big256"
)

var (
	ErrState         = errors.New("inverse: invalid or unsupported snapshot")
	ErrBounds        = errors.New("inverse: trade outside contract bounds")
	ErrRounding      = errors.New("inverse: native rounding or custody limit")
	ErrController    = errors.New("inverse: unsupported protocol fee controller")
	ray              = big256.TenPow(27)
	maxDelta         = new(uint256.Int).SubUint64(new(uint256.Int).Lsh(big256.U1, 127), 1)
	maxReserve       = new(uint256.Int).SubUint64(new(uint256.Int).Lsh(big256.U1, 112), 1)
	q128             = new(uint256.Int).Lsh(big256.U1, 128)
	q192             = new(uint256.Int).Lsh(big256.U1, 192)
	maxInitialShares = big256.TenPow(30)
	maxRelativePrice = big256.TenPow(36)
	maxIndex         = big256.TenPow(45)
	lowerSqrt        = sqrtTick(minTick)
	upperSqrt        = sqrtTick(maxTick)
)

const minTick = -887220
const maxTick = 887220

// md and up are Solidity FullMath (512-bit products) with explicit EVM result bounds below. add, sub and
// mul are used only where the operand bounds keep the result in [0, 2^256). Helpers never mutate arguments.
func n(x int64) *uint256.Int             { return uint256.NewInt(uint64(x)) }
func add(a, b *uint256.Int) *uint256.Int { return new(uint256.Int).Add(a, b) }
func sub(a, b *uint256.Int) *uint256.Int { return new(uint256.Int).Sub(a, b) }
func mul(a, b *uint256.Int) *uint256.Int { return new(uint256.Int).Mul(a, b) }
func div(a, b *uint256.Int) *uint256.Int { return new(uint256.Int).Div(a, b) }
func md(a, b, c *uint256.Int) *uint256.Int {
	return big256.MulDivDown(new(uint256.Int), a, b, c)
}
func up(a, b, c *uint256.Int) *uint256.Int {
	return big256.MulDivUp(new(uint256.Int), a, b, c)
}
func absdiff(a, b *uint256.Int) *uint256.Int {
	if a.Lt(b) {
		return sub(b, a)
	}
	return sub(a, b)
}
func positiveBound(a, limit *uint256.Int) bool { return !a.IsZero() && !a.Gt(limit) }

func (s Extra) validate() error {
	if s.Version != 1 || !s.Live || s.BlockNumber == 0 || s.ProtocolFee&0xfff > 1000 || s.ProtocolFee>>12 > 1000 {
		return ErrState
	}
	if s.InitialShares.CmpUint64(1e18) < 0 || s.InitialShares.Gt(maxInitialShares) ||
		s.InitialQuote.CmpUint64(1e12) < 0 || !positiveBound(&s.InitialQuote, maxReserve) || s.InitialQuote.Cmp(&s.InitialShares) >= 0 {
		return ErrState
	}
	if s.ReserveShares.CmpUint64(1e9) < 0 || s.ReserveShares.Gt(&s.InitialShares) || !positiveBound(&s.ReserveQuote, maxReserve) ||
		s.Index.Lt(ray) || !positiveBound(&s.Index, maxIndex) ||
		s.Index.Gt(md(maxDelta, ray, &s.InitialShares)) || s.CustodiedShares.Lt(&s.ReserveShares) || s.CustodiedShares.Gt(&s.InitialShares) ||
		!positiveBound(&s.Liquidity, maxDelta) || s.Tick < minTick || s.Tick >= maxTick {
		return ErrState
	}
	for _, v := range []*uint256.Int{&s.NativeQuote, &s.HookQuote, &s.NativeInverse, &s.Fees0, &s.Fees1} {
		if v.Gt(maxDelta) {
			return ErrState
		}
	}
	if s.RoundingQuote.Gt(maxReserve) || s.Sequence == (uint256.Int{^uint64(0), ^uint64(0), ^uint64(0), ^uint64(0)}) {
		return ErrState
	}
	if !s.SqrtPriceX96.Gt(lowerSqrt) || !s.SqrtPriceX96.Lt(upperSqrt) ||
		s.NativeInverse.Gt(md(&s.CustodiedShares, &s.Index, ray)) ||
		add(&s.HookQuote, &s.NativeQuote).Lt(add(&s.ReserveQuote, &s.RoundingQuote)) {
		return ErrState
	}
	tick, err := v3utils.GetTickAtSqrtRatioV2(&s.SqrtPriceX96)
	if err != nil || (s.Tick != tick && (s.Tick != tick-1 || !s.SqrtPriceX96.Eq(sqrtTick(tick)))) {
		return ErrState
	}
	return nil
}

func quote(s Extra, zeroForOne bool, input *uint256.Int) (*uint256.Int, Extra, error) {
	if err := s.validate(); err != nil {
		return nil, s, err
	}
	if input == nil || !positiveBound(input, maxDelta) {
		return nil, s, ErrBounds
	}
	buy := zeroForOne != s.Inverse0
	pf := s.ProtocolFee >> 12
	if zeroForOne {
		pf = s.ProtocolFee & 0xfff
	}
	fee := int64(pf) + 3000 - int64(pf)*3000/1_000_000
	x, y, idx := s.ReserveShares.Clone(), s.ReserveQuote.Clone(), s.Index.Clone()
	var shares, qt *uint256.Int
	refInput := input
	rin, rout := y, x
	if !buy {
		refInput = up(input, ray, idx)
		rin, rout = x, y
	}
	if !positiveBound(refInput, maxReserve) {
		return nil, s, ErrBounds
	}
	effective := mul(refInput, n(1_000_000-fee))
	output := md(effective, rout, add(mul(rin, n(1_000_000)), effective))
	if output.IsZero() {
		return nil, s, ErrBounds
	}
	if buy {
		shares, qt = output, input
	} else {
		shares, qt = refInput, output
	}
	protocolInput := up(refInput, n(int64(pf)), n(1_000_000))
	nx, ny := sub(x, shares), sub(add(y, qt), protocolInput)
	if !buy {
		nx, ny = sub(add(x, shares), protocolInput), sub(y, qt)
	}
	if nx.Lt(n(1e9)) || nx.Gt(&s.InitialShares) || !positiveBound(ny, maxReserve) {
		return nil, s, ErrBounds
	}
	relative := md(ny, mul(&s.InitialShares, ray), mul(nx, &s.InitialQuote))
	if relative.Lt(n(1e18)) || relative.Gt(maxRelativePrice) {
		return nil, s, ErrBounds
	}
	ni := md(relative, relative, ray)
	if ni.Lt(ray) || ni.Gt(maxIndex) || ni.Gt(md(maxDelta, ray, &s.InitialShares)) ||
		(buy && !ni.Gt(idx)) || (!buy && !ni.Lt(idx)) {
		return nil, s, ErrBounds
	}
	nativeIn, out := sub(input, n(1)), md(shares, ni, ray)
	if !buy {
		nativeIn, out = md(shares, ni, ray), qt
	}
	if nativeIn.IsZero() || !nativeIn.Lt(input) || !positiveBound(out, maxDelta) {
		return nil, s, ErrBounds
	}
	vs, vq := mul(x, n(1_000_000-fee)), mul(y, n(1_000_000-fee))
	if buy {
		vs = add(vs, mul(shares, n(fee-int64(pf))))
	} else {
		vq = add(vq, mul(qt, n(fee-int64(pf))))
	}
	vi := md(div(vs, n(1_000_000-int64(pf))), ni, ray)
	vq = div(vq, n(1_000_000-int64(pf)))
	if !positiveBound(vi, maxDelta) || !positiveBound(vq, maxDelta) {
		return nil, s, ErrBounds
	}
	// Remove the previous full-range position, including collectable LP fees.
	recovered0, recovered1, err := positionAmounts(&s.SqrtPriceX96, &s.Liquidity, false)
	if err != nil {
		return nil, s, err
	}
	recovered0 = add(recovered0, &s.Fees0)
	recovered1 = add(recovered1, &s.Fees1)
	recoveredInv, recoveredQuote := recovered0, recovered1
	if !s.Inverse0 {
		recoveredInv, recoveredQuote = recovered1, recovered0
	}
	if recovered0.Gt(maxDelta) || recovered1.Gt(maxDelta) {
		return nil, s, ErrRounding
	}
	loss, negative := new(uint256.Int).SubOverflow(&s.NativeQuote, recoveredQuote)
	if negative || loss.GtUint64(32) || loss.Gt(&s.RoundingQuote) || recoveredInv.Gt(&s.NativeInverse) {
		return nil, s, ErrRounding
	}
	// Re-denominate idle custody and install the next full-range position.
	start, err := sqrtPrice(vi, vq, s.Inverse0)
	if err != nil {
		return nil, s, err
	}
	liq := new(uint256.Int).Sqrt(mul(vi, vq))
	d0, d1, err := positionAmounts(start, liq, true)
	if err != nil {
		return nil, s, err
	}
	depositInv, depositQuote := d0, d1
	if !s.Inverse0 {
		depositInv, depositQuote = d1, d0
	}
	hookQuote, negative := new(uint256.Int).SubOverflow(add(&s.HookQuote, recoveredQuote), depositQuote)
	if negative || depositInv.Gt(md(&s.CustodiedShares, ni, ray)) || !positiveBound(d0, maxDelta) || !positiveBound(d1, maxDelta) {
		return nil, s, ErrRounding
	}
	tick, err := v3utils.GetTickAtSqrtRatioV2(start)
	if err != nil {
		return nil, s, err
	}
	if start.Eq(&s.SqrtPriceX96) {
		tick = s.Tick
	} else if start.Lt(&s.SqrtPriceX96) && tick%15360 == 0 && start.Eq(sqrtTick(tick)) {
		tick--
	}
	end, nt, nativeOut, proto, lpFees, err := nativeSwap(start, tick, liq, nativeIn, zeroForOne, fee, int64(pf))
	if err != nil {
		return nil, s, err
	}
	bound := add(up(n(32), vq, vi), n(32))
	if buy {
		bound = add(add(up(n(32), vi, vq), up(n(32), ni, ray)), n(32))
	}
	if !positiveBound(nativeOut, maxDelta) || absdiff(nativeOut, out).Gt(bound) {
		return nil, s, ErrRounding
	}
	down := buy == s.Inverse0
	if (down && !end.Lt(&s.SqrtPriceX96)) || (!down && !end.Gt(&s.SqrtPriceX96)) {
		return nil, s, ErrBounds
	}
	expected := md(md(ny, ray, nx), ray, ni)
	actual := md(end, mul(end, ray), q192)
	if !s.Inverse0 {
		if actual.IsZero() {
			return nil, s, ErrBounds
		}
		actual = md(ray, ray, actual)
	}
	if absdiff(actual, expected).Gt(add(div(expected, n(10_000_000)), n(2))) {
		return nil, s, ErrRounding
	}
	custody := s.CustodiedShares.Clone()
	nativeQuote, nativeInv := depositQuote, depositInv
	var short bool // a balance below went negative: ErrRounding, in the final check
	if buy {
		if proto.Gt(protocolInput) {
			return nil, s, ErrRounding
		}
		custody = sub(custody, shares)
		nativeQuote = add(nativeQuote, sub(nativeIn, proto))
		nativeInv, short = new(uint256.Int).SubOverflow(nativeInv, nativeOut)
		hookQuote = add(hookQuote, n(1))
	} else {
		if !proto.IsZero() && !s.FeeControllerSupported {
			return nil, s, ErrController
		}
		feeShares := up(proto, ray, ni)
		if feeShares.Gt(protocolInput) {
			return nil, s, ErrRounding
		}
		custody = sub(add(custody, shares), feeShares)
		var shortQuote, shortHook bool
		nativeQuote, shortQuote = new(uint256.Int).SubOverflow(nativeQuote, nativeOut)
		nativeInv = add(nativeInv, sub(nativeIn, proto))
		hookQuote, shortHook = new(uint256.Int).SubOverflow(add(hookQuote, nativeOut), out)
		short = shortQuote || shortHook
	}
	rounding := sub(&s.RoundingQuote, loss)
	if short || custody.Lt(nx) ||
		nativeInv.Gt(md(custody, ni, ray)) || add(nativeQuote, hookQuote).Lt(add(ny, rounding)) {
		return nil, s, ErrRounding
	}
	next := s
	next.ReserveShares = *nx
	next.ReserveQuote = *ny
	next.Index = *ni
	next.CustodiedShares = *custody
	next.NativeInverse = *nativeInv
	next.NativeQuote = *nativeQuote
	next.HookQuote = *hookQuote
	next.RoundingQuote = *rounding
	next.SqrtPriceX96 = *end
	next.Liquidity = *liq
	next.Tick = nt
	next.Sequence.AddUint64(&s.Sequence, 1)
	next.Fees0.Clear()
	next.Fees1.Clear()
	if zeroForOne {
		next.Fees0 = *lpFees
	} else {
		next.Fees1 = *lpFees
	}
	return out, next, nil
}

func sqrtTick(tick int) *uint256.Int {
	var x uint256.Int
	_ = v3utils.GetSqrtRatioAtTickV2(tick, &x)
	return &x
}
func sqrtPrice(inverse, quote *uint256.Int, inverse0 bool) (*uint256.Int, error) {
	num, den := quote, inverse
	if !inverse0 {
		num, den = inverse, quote
	}
	result := new(uint256.Int)
	if div(num, den).BitLen() <= 64 {
		result.Sqrt(md(num, q192, den))
	} else {
		result.Sqrt(md(num, q128, den))
		result.Lsh(result, 32)
	}
	if !result.Gt(lowerSqrt) || !result.Lt(upperSqrt) {
		return nil, ErrBounds
	}
	return result, nil
}
func positionAmounts(sqrt, liq *uint256.Int, roundUp bool) (*uint256.Int, *uint256.Int, error) {
	var a, b uint256.Int
	if err := v3utils.GetAmount0DeltaV2(sqrt, upperSqrt, liq, roundUp, &a); err != nil {
		return nil, nil, err
	}
	if err := v3utils.GetAmount1DeltaV2(lowerSqrt, sqrt, liq, roundUp, &b); err != nil {
		return nil, nil, err
	}
	return &a, &b, nil
}

// Match v4-core's bitmap-word steps, not merely the two initialized ticks.
// Fee rounding (including protocol collection) happens at EVERY such step.
func nativeSwap(start *uint256.Int, tick int, liq, input *uint256.Int, zero bool, fee, pf int64) (end *uint256.Int, endTick int, out, protocol, lpFees *uint256.Int, err error) {
	end = start.Clone()
	out = n(0)
	protocol = n(0)
	growth := n(0)
	remaining := input.Clone()
	for steps := 0; !remaining.IsZero(); steps++ {
		if steps > 120 {
			return nil, 0, nil, nil, nil, ErrBounds
		}
		compressed := tick / 60
		if tick < 0 && tick%60 != 0 {
			compressed--
		}
		var next int
		if zero {
			next = max((compressed>>8)*256*60, minTick)
		} else {
			next = min((((compressed+1)>>8)*256+255)*60, maxTick)
		}
		target := sqrtTick(next)
		sn, si, so, sf, e := computeSwapStepExactIn(end, target, liq, remaining, uint64(fee))
		if e != nil {
			return nil, 0, nil, nil, nil, e
		}
		paid := add(si, sf)
		remaining = sub(remaining, paid)
		p := md(paid, n(pf), n(1_000_000))
		protocol = add(protocol, p)
		growth = add(growth, md(sub(sf, p), q128, liq)) // pf <= fee, so p <= sf
		out = add(out, so)
		end = sn.Clone()
		if end.Eq(target) {
			tick = next
			if zero {
				tick--
			}
			if next == minTick || next == maxTick {
				return nil, 0, nil, nil, nil, ErrBounds
			}
		} else {
			tick, e = v3utils.GetTickAtSqrtRatioV2(sn)
			if e != nil {
				return nil, 0, nil, nil, nil, e
			}
		}
	}
	if out.IsZero() {
		return nil, 0, nil, nil, nil, ErrBounds
	}
	return end, tick, out, protocol, md(growth, liq, q128), nil
}
